# Troubleshooting Runbook & FAQ

Use this runbook to diagnose and resolve common issues with KubeTorrent's VPN gateway, DNS, authentication/Passkeys, user Pods, storage, and Ingress.

---

## Quick Health Check

Start by checking the overall state of the `kubetorrent` namespace:

```bash
kubectl get pods,svc,pvc,ingress -n kubetorrent -o wide
```

Expected healthy state:
- `kubetorrent-portal-*`: `1/1 Running`
- `kubetorrent-vpn-gateway-*`: `2/2 Running` (`wireguard` + `pod-gateway`)
- `kubetorrent-client-<user>-*`: `2/2 Running` (`gateway-sidecar` + `qbittorrent`)
- `kubetorrent-portal-data` and `kubetorrent-configs` PVCs: `Bound`

---

## VPN Gateway & DNS Issues

### `kubetorrent-vpn-gateway` fails readiness/liveness or CrashLoops

**Symptoms**:
- `wireguard` container restarts repeatedly or fails `/gluetun-entrypoint healthcheck`.
- Logs show WireGuard handshake timeouts or invalid config errors.

**Check logs**:
```bash
kubectl logs -n kubetorrent deployment/kubetorrent-vpn-gateway -c wireguard --tail=100
```

**Common causes & fixes**:
1. **Placeholder or malformed WireGuard config**: Verify `Secret/wireguard-config` contains your real `wg-proton.conf` (not `REPLACE_WITH_PRIVATE_KEY` from the template):
   ```bash
   kubectl get secret wireguard-config -n kubetorrent -o jsonpath='{.data.wg-proton\.conf}' | base64 -d | grep -E '^\[(Interface|Peer)\]|^Endpoint'
   ```
   Re-apply the secret and restart `kubetorrent-vpn-gateway` if needed.
2. **Missing `/dev/net/tun` on the node**: Check `kubectl describe pod -n kubetorrent -l app.kubernetes.io/name=kubetorrent-vpn-gateway` for `hostPath type check failed: /dev/net/tun is not a character device`. Load the kernel module on the node (`sudo modprobe tun`) and ensure `/dev/net/tun` exists.
3. **`NET_ADMIN` blocked by Pod Security Admission**: Ensure the `kubetorrent` namespace is not enforcing the `restricted` Pod Security Standard (`pod-security.kubernetes.io/enforce: restricted` blocks `NET_ADMIN` and `hostPath`). Use `privileged` or adjust admission policies for the `kubetorrent` namespace.
4. **Expired/revoked WireGuard peer key or blocked UDP 51820**: Verify your firewall allows outbound UDP traffic to the WireGuard `Endpoint` port, and regenerate the key with your VPN provider if expired.

---

### `pod-gateway` fails to bind port 53 or client Pods cannot resolve domains

**Symptoms**:
- `pod-gateway` logs show `dnsmasq: failed to create listening socket for port 53: Address already in use`.
- qBittorrent cannot resolve tracker hostnames or search plugins fail with DNS errors.

**Why this happens**:
- Gluetun runs an internal DNS server on port 53 by default, which conflicts with `pod-gateway`'s `dnsmasq`.
- In `k8s/base/vpn-gateway-deployment.yaml`, Gluetun must keep `DNS_SERVER=off`, `DOT=off`, and `DNS_ADDRESS=1.1.1.1`.
- Client Pods must have `dnsConfig.options: [{name: ndots, value: "1"}]` (set in `portal/internal/k8s/provisioner.go`) so Alpine/musl does not append cluster search domains before querying external tracker names.

**Verify DNS inside a client Pod**:
```bash
kubectl exec -n kubetorrent deployment/kubetorrent-client-<user> -c qbittorrent -- cat /etc/resolv.conf
kubectl exec -n kubetorrent deployment/kubetorrent-client-<user> -c qbittorrent -- nslookup cloudflare.com
```

If an older client Pod predates the `ndots: 1` change, delete its Deployment (`kubectl delete deployment kubetorrent-client-<user> -n kubetorrent`) and restart `kubetorrent-portal` so it recreates the Deployment with the updated spec.

---

### Verify VPN Tunnel & Kill-Switch (No IP Leak)

Compare the public IP seen by `kubetorrent-vpn-gateway` and a user's `qbittorrent` container against your node's real ISP IP:

```bash
# Public IP reported by Gluetun's control server
kubectl exec -n kubetorrent deployment/kubetorrent-portal -- \
  wget -qO- http://kubetorrent-vpn-gateway.kubetorrent.svc.cluster.local:8000/v1/publicip/ip

# Public IP observed directly from a user's qBittorrent container
kubectl exec -n kubetorrent deployment/kubetorrent-client-<user> -c qbittorrent -- \
  curl -fsS https://ifconfig.me && echo
```

Both should report your VPN provider's exit IP. If `kubetorrent-vpn-gateway` is scaled down or the WireGuard tunnel drops, `VPN_BLOCK_OTHER_TRAFFIC="true"` and Gluetun's kill-switch ensure external traffic from client Pods fails rather than leaking via your ISP.

---

### Top bar shows `KubeTorrent` without VPN IP or ISP

**Symptoms**:
- After signing into qBittorrent, the top bar displays only `KubeTorrent` instead of `KubeTorrent - <IP> (<ISP>)`.

**Causes & fixes**:
1. **Gluetun control server unreachable**: The portal queries `http://<GATEWAY_HOST>:8000/v1/publicip/ip` with a 2-second timeout. Verify `Service/kubetorrent-vpn-gateway` includes port `8000` (`http-control`) and that `kubetorrent-vpn-gateway` is healthy.
2. **Cache delay**: Successful lookups are cached in the portal for **60 seconds**. Refresh the page after the VPN gateway finishes connecting.
3. **ISP name missing**: If Gluetun's response omits `organization`, the portal falls back to `http://ip-api.com/json/<IP>?fields=isp,org`. If outbound HTTP from `kubetorrent-portal` is firewalled, only the IP will be shown (or plain `KubeTorrent` if Gluetun itself failed).

---

## Authentication, Sessions & Passkeys (WebAuthn)

### Passkey registration or login fails

**Symptoms**:
- Browser reports `NotAllowedError`, `SecurityError`, or portal returns `400 passkey registration failed` / `401 passkey verification failed`.

**Checklist**:
1. **HTTPS required**: WebAuthn only works over `https://` (or `http://localhost` for local testing). Accessing the portal via a raw IP address (e.g., `http://192.168.1.50:30080`) will fail WebAuthn checks.
2. **`RP_ID` and `RP_ORIGINS` mismatch**: In `ConfigMap/kubetorrent-portal-config`:
   - `RP_ID` must match the exact domain (e.g., `torrent.example.com`, no `https://`, no port).
   - `RP_ORIGINS` must match the exact browser origin including scheme and port if non-standard (e.g., `https://torrent.example.com`).
   - After editing `kubetorrent-portal-config`, restart the portal:
     ```bash
     kubectl rollout restart deployment/kubetorrent-portal -n kubetorrent
     ```
3. **`COOKIE_SECURE` mismatch**: If testing over plain HTTP (not `localhost` or without TLS), browsers will not send `Secure` cookies (`kubetorrent_challenge` and `kubetorrent_session`), causing `invalid or expired challenge` or instant redirect back to `/login`. Always serve production traffic over HTTPS, or set `COOKIE_SECURE=false` strictly for local HTTP testing.
4. **5-minute challenge timeout or portal restart**: WebAuthn challenges are stored in memory in `kubetorrent-portal` with a 5-minute TTL. Ensure `kubetorrent-portal` has `replicas: 1` (never scale > 1, or `begin` and `finish` can hit different Pods).
5. **Authenticator doesn't support discoverable/resident keys**: KubeTorrent configures `ResidentKeyRequirementRequired`. Use a modern platform authenticator (Touch ID, Face ID, Windows Hello, Android/iOS Passkeys, Bitwarden/1Password) or a FIDO2 security key (e.g., YubiKey 5 series) rather than legacy U2F-only keys.

---

### Login succeeds briefly, then immediately redirects back to `/login`

**Common causes**:
- **`COOKIE_SECURE=true` over HTTP**: The browser discards the `kubetorrent_session` cookie on non-HTTPS connections. Ensure your Ingress or external reverse proxy serves HTTPS, and verify you are visiting `https://...`.
- **Sessions lost after portal restart**: Check `kubectl logs -n kubetorrent deployment/kubetorrent-portal` for `WARNING: SESSION_SECRET not set; generated ephemeral secret`. Ensure `Secret/portal-secret` defines `SESSION_SECRET` and is mounted via `envFrom`.

---

### Admin account locked out / forgotten password

If you lost access to the `admin` account and have no other admin user:

1. Ensure `kubectl` access to the cluster.
2. Inspect and reset the admin password hash, or remove the admin entry from `/data/portal/users.json` so it re-bootstraps from `ConfigMap/kubetorrent-users` (or `ADMIN_INITIAL_PASSWORD`) on restart:

```bash
PORTAL_POD=$(kubectl get pod -n kubetorrent -l app.kubernetes.io/name=kubetorrent-portal -o jsonpath='{.items[0].metadata.name}')

# Back up users.json first
kubectl cp "kubetorrent/${PORTAL_POD}:/data/portal/users.json" ./users.json.bak
```

You can generate a bcrypt hash locally (or remove just the `admin` object from `users.json` while setting `ADMIN_INITIAL_PASSWORD` temporarily on `kubetorrent-portal`), copy the updated `users.json` back into `/data/portal/users.json`, and restart `kubetorrent-portal`:

```bash
kubectl rollout restart deployment/kubetorrent-portal -n kubetorrent
```

Sign in with the recovered password, immediately change it at `/account`, and remove any temporary `ADMIN_INITIAL_PASSWORD` environment variable.

---

## User Pods, Provisioning & qBittorrent Issues

### `502 Bad Gateway` — `qBittorrent backend unavailable`

**Symptoms**:
- After signing in, `/` returns `502 Bad Gateway` with `qBittorrent backend unavailable: ...`.

**Diagnose**:
```bash
kubectl get pods,svc,endpoints -n kubetorrent -l kubetorrent.io/user=<user>
kubectl describe pod -n kubetorrent -l kubetorrent.io/user=<user>
```

**Common causes & fixes**:
1. **Pod is still starting**: New user Pods take 15–60 seconds to pull images, run `init-qbittorrent-config` and `gateway-init`, and pass the TCP `8080` readiness probe (`initialDelaySeconds: 10`). Refresh once the Pod reaches `2/2 Running`.
2. **VPN Gateway not ready**: `gateway-init` waits for `kubetorrent-vpn-gateway` to resolve and respond over VXLAN. Check `kubetorrent-vpn-gateway` first.
3. **NetworkPolicy blocking traffic**: Verify `kubetorrent-portal` Pods retain label `app.kubernetes.io/component: portal` and client Pods retain `app.kubernetes.io/component: client`.
4. **qBittorrent WebUI port changed manually**: If the user changed WebUI port inside qBittorrent settings away from `8080`, the portal can no longer reach it. Reset `WebUI\Port=8080` in `/config/qBittorrent/qBittorrent.conf` on `PVC/kubetorrent-configs` (`subPath: <user>`) and restart the client Pod.

---

### Client Pod stuck in `Pending` or `ContainerCreating` (`Multi-Attach error`)

**Symptoms**:
- `kubectl describe pod` shows `Multi-Attach error for volume ... Volume is already exclusively attached to one node and can't be attached to another` or `pod has unbound immediate PersistentVolumeClaims`.

**Causes & fixes**:
1. **Multi-node cluster with `ReadWriteOnce` PVC**: `kubetorrent-configs` is a single `ReadWriteOnce` PVC shared across all client Pods (`subPath: <user>`). If Kubernetes schedules a second user's Pod onto a different node, block storage cannot attach to two nodes at once.
   - **Fix A**: Pin all client Pods to the same node (or use a single-node cluster).
   - **Fix B**: Provision `kubetorrent-configs` with a `ReadWriteMany` StorageClass (e.g., NFS, CephFS, Longhorn RWX) and mount shared storage at `HOST_DOWNLOADS_PATH`.
2. **No default StorageClass**: If PVCs stay `Pending`, check `kubectl get storageclass` and `kubectl describe pvc -n kubetorrent`. Mark a StorageClass as default or run `./scripts/configure.sh`.

---

### Client Pod stuck in `Init:0/2` or `Init:1/2`

- **Stuck in `Init:0/2` (`init-qbittorrent-config`)**: Check logs with:
  ```bash
  kubectl logs -n kubetorrent deployment/kubetorrent-client-<user> -c init-qbittorrent-config
  ```
  Usually caused by volume mount issues on `kubetorrent-configs` or host filesystem errors on `HOST_DOWNLOADS_PATH`.
- **Stuck in `Init:1/2` (`gateway-init`)**: Check logs with:
  ```bash
  kubectl logs -n kubetorrent deployment/kubetorrent-client-<user> -c gateway-init
  ```
  Usually caused by `kubetorrent-vpn-gateway` not being ready, `VXLAN_ID` / `VXLAN_IP_NETWORK` mismatch between `vpn-gateway-deployment.yaml` and `kubetorrent-portal-config`, or CNI/firewall blocking UDP port `4789` between nodes.

---

### Permission denied when qBittorrent writes downloads

**Symptoms**:
- Torrents immediately enter **Errored** state in qBittorrent; logs show `Permission denied` writing to `/downloads` or `/downloads/.incomplete`.

**Cause & fix**:
- The `qbittorrent` container runs with `PUID=1000` and `PGID=1000`, while `init-qbittorrent-config` creates `/downloads/<user>` as `root` if the directory did not already exist.
- Fix ownership on the host node:
  ```bash
  sudo chown -R 1000:1000 /srv/kubetorrent/downloads/<user>
  ```

---

### Admin Console fails to provision/delete users or shows `local-noop`

**Symptoms**:
- Creating a user fails with `failed to provision Kubernetes Pod: ... is forbidden` or `failed to update kubetorrent-users ConfigMap`.
- Pod status shows `local-noop`.

**Fixes**:
- **RBAC errors**: Ensure `k8s/base/rbac-portal.yaml` is applied and `kubetorrent-portal` runs with `serviceAccountName: kubetorrent-portal` in the same namespace as `K8S_NAMESPACE`.
- **`local-noop` in-cluster**: Means `rest.InClusterConfig()` failed. Verify `automountServiceAccountToken` is not disabled on the ServiceAccount or Pod.

---

### `413 Request Entity Too Large` when uploading `.torrent` files

- `k8s/base/ingress.yaml` sets `nginx.ingress.kubernetes.io/proxy-body-size: "64m"`.
- If you use a different Ingress controller (Traefik, HAProxy, Envoy) or an external reverse proxy in front of NodePort `30080`, raise its client max body size limit (e.g., `client_max_body_size 64m;` in Nginx).

---

### qBittorrent WebUI returns `401 Unauthorized` or `403 Forbidden`

KubeTorrent disables qBittorrent's built-in login because the portal enforces authentication:
- `init-qbittorrent-config` writes `WebUI\LocalHostAuth=false`, `WebUI\AuthSubnetWhitelistEnabled=true`, and `WebUI\AuthSubnetWhitelist=0.0.0.0/0` to `qBittorrent.conf` on first boot.
- `portal/internal/proxy/proxy.go` rewrites `Host`, `Origin`, and `Referer` headers to match the backend Service so qBittorrent's CSRF protection accepts proxied requests.

If a user accidentally turned off `Bypass authentication for clients in whitelisted IP subnets` inside qBittorrent Settings → Web UI, re-enable those three keys in `/config/qBittorrent/qBittorrent.conf` and restart `kubetorrent-client-<user>`.

---

## Storage, Ingress & TLS Issues

### Browser shows TLS certificate error or invalid certificate on Ingress

`k8s/base/ingress.yaml` references `secretName: kubetorrent-tls`, which is **not** created automatically by `scripts/configure.sh`. Create `Secret/kubetorrent-tls` manually or configure `cert-manager`, or terminate TLS in an external reverse proxy forwarding to NodePort `30080`. See [Deployment & Configuration Guide](deployment.md#2-configure-https--external-access).

---

## Frequently Asked Questions (FAQ)

**Q: Does adding or deleting a user interrupt other users' downloads?**
No. Each user runs in an isolated `Deployment` (`kubetorrent-client-<user>`). Creating or deleting a user via `/admin` does not restart `kubetorrent-portal`, `kubetorrent-vpn-gateway`, or any other user's Pod.

**Q: Can an admin user also have a torrent client?**
Admin accounts created with the **Admin only** checkbox in `/admin` (like the default `admin` account) have no `backend_url` and redirect to `/admin`. Best practice is to keep admin and torrent accounts separate (e.g., `admin` for management and a regular user account for torrents).

**Q: Where are downloaded files stored on the server?**
Under `HOST_DOWNLOADS_PATH/<username>` on the Kubernetes node running the client Pod — `/srv/kubetorrent/downloads/<username>` by default (or `/tmp/kubetorrent-downloads/<username>` in the `local` overlay).

**Q: Why aren't a user's downloads deleted when I delete the user in `/admin`?**
To prevent accidental data loss. Deleting a user removes their account, `Deployment`, and `Service`, while leaving `/srv/kubetorrent/downloads/<username>` and their `kubetorrent-configs` subdirectory intact for manual archival or cleanup.

**Q: Can I use a WireGuard provider other than ProtonVPN?**
Yes. Although the secret key is named `wg-proton.conf`, Gluetun is configured with `VPN_SERVICE_PROVIDER=custom` and `VPN_TYPE=wireguard`, so any standard WireGuard configuration file works as long as it is stored under the `wg-proton.conf` key in `Secret/wireguard-config`.

**Q: Can I scale `kubetorrent-portal` to multiple replicas?**
No. `kubetorrent-portal` stores `users.json` on a `ReadWriteOnce` PVC and keeps WebAuthn login/registration challenges in memory. Keep `replicas: 1` with `strategy.type: Recreate`.
