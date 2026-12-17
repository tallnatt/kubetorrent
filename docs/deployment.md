# Deployment & Configuration Guide

This guide covers prerequisites, installation, networking, storage, security, and all configuration options for **KubeTorrent**.

---

## Architecture Overview

KubeTorrent runs three workload types in the `kubetorrent` namespace:

1. **`kubetorrent-portal`** (`Deployment`, 1 replica, `Recreate` strategy)
   - Runs **outside** the WireGuard tunnel using image `ghcr.io/tallnatt/kubetorrent-portal:latest` (non-root UID `10001`).
   - Serves `/login`, `/account`, `/admin`, `/logout`, and `/healthz`.
   - Authenticates users via bcrypt passwords or WebAuthn Passkeys and sets an HMAC-SHA256 signed `kubetorrent_session` cookie (24-hour TTL).
   - Reverse-proxies all other paths (`/*`) to each authenticated user's isolated qBittorrent Service (`http://kubetorrent-client-<user>.<namespace>.svc.cluster.local:8080`), injecting a 42px top navigation bar with the live VPN public IP & ISP (fetched from Gluetun's HTTP control server on port `8000` and cached for 60 seconds).
   - Dynamically creates and deletes per-user `Deployment` and `Service` resources via the Kubernetes API and keeps `ConfigMap/kubetorrent-users` synchronized.
   - Exposed via `Service/kubetorrent-portal` (`type: NodePort`, port `80` → container `8080`, static `nodePort: 30080`) and `Ingress/kubetorrent-ingress`.

2. **`kubetorrent-vpn-gateway`** (`Deployment`, 1 replica, `Recreate` strategy)
   - Runs `qmcgaw/gluetun:v3.40` (WireGuard tunnel + kill-switch + HTTP control server on port `8000`) alongside `ghcr.io/angelnu/pod-gateway:v1.13.0` (VXLAN tunnel endpoint on UDP `4789` and `dnsmasq` on UDP `53`).
   - Gluetun's internal DNS server and DoT are disabled (`DNS_SERVER=off`, `DOT=off`, `DNS_ADDRESS=1.1.1.1`) so `pod-gateway`'s `dnsmasq` can bind UDP port `53` and forward external DNS queries through the VPN tunnel while keeping `cluster.local` resolution local.
   - Exposed internally via headless `Service/kubetorrent-vpn-gateway` (`clusterIP: None`, ports `4789/UDP`, `53/UDP`, `8000/TCP`).

3. **`kubetorrent-client-<user>`** (one `Deployment` + `ClusterIP` `Service` per non-admin user)
   - Automatically reconciled on portal startup and managed via `/admin`.
   - Init containers:
     - `init-qbittorrent-config` (`busybox:1.37`): creates `/config/qBittorrent` and `/downloads/<user>`, and writes a starter `qBittorrent.conf` if one does not exist (WebUI on port `8080`, `WebUI\LocalHostAuth=false`, `WebUI\AuthSubnetWhitelist=0.0.0.0/0`, default save path `/downloads`, temp path `/downloads/.incomplete`, BitTorrent port `6881`).
     - `gateway-init` (`pod-gateway`): configures the VXLAN tunnel and routing table so all external traffic routes through `kubetorrent-vpn-gateway`, while cluster CIDRs (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`) bypass the VPN.
   - Runtime containers:
     - `gateway-sidecar` (`pod-gateway`): maintains the VXLAN link and gateway routing.
     - `qbittorrent` (`lscr.io/linuxserver/qbittorrent:latest`, `PUID=1000`, `PGID=1000`, `TZ=UTC`): serves WebUI on TCP `8080` and runs BitTorrent on port `6881`.
   - Uses `dnsConfig.options: [{name: ndots, value: "1"}]` so Alpine/musl and qBittorrent reliably resolve external tracker/domain names through `pod-gateway`.

---

## Prerequisites

Before deploying KubeTorrent, verify your Kubernetes nodes and cluster meet these requirements (they are not automated by `k8s/base` or `scripts/configure.sh`):

- **Kubernetes cluster & operator CLI**: Ensure `kubectl` (v1.26+ recommended, supporting `kubectl apply -k`) and `openssl` are installed on the machine running `./scripts/configure.sh`:
  ```bash
  kubectl cluster-info
  openssl version
  ```
- **Node kernel modules (`tun` and `vxlan`)**:
  - The node running `kubetorrent-vpn-gateway` must expose `/dev/net/tun` (mounted as a `CharDevice` hostPath), and `pod-gateway` requires kernel `vxlan` support on gateway and client nodes:
    ```bash
    sudo modprobe tun
    sudo modprobe vxlan
    printf "tun\nvxlan\n" | sudo tee /etc/modules-load.d/kubetorrent.conf
    lsmod | grep -E '^(tun|vxlan)'
    ls -l /dev/net/tun
    ```
- **Pod Security & `NET_ADMIN` capability**:
  - Cluster Pod Security admission must allow the `NET_ADMIN` capability and `hostPath` volumes in the `kubetorrent` namespace (required by `gluetun`, `pod-gateway`, `gateway-init`, and `gateway-sidecar`):
    ```bash
    kubectl create namespace kubetorrent --dry-run=client -o yaml | kubectl apply -f -
    kubectl label namespace kubetorrent \
      pod-security.kubernetes.io/enforce=privileged \
      pod-security.kubernetes.io/audit=privileged \
      pod-security.kubernetes.io/warn=privileged \
      --overwrite
    ```
- **Node firewall & ports**:
  - Outbound UDP to your WireGuard endpoint port (commonly `51820/UDP`), inbound `30080/TCP` (NodePort) or `80/TCP` & `443/TCP` (Ingress), and node-to-node `4789/UDP` (VXLAN), `53/UDP` (VPN DNS), and `8000/TCP` (Gluetun control API) on multi-node clusters.
  - UFW (Ubuntu/Debian):
    ```bash
    sudo ufw allow 30080/tcp
    sudo ufw allow out 51820/udp
    sudo ufw allow from <NODE_SUBNET_CIDR> to any port 4789 proto udp
    sudo ufw allow from <NODE_SUBNET_CIDR> to any port 53 proto udp
    sudo ufw allow from <NODE_SUBNET_CIDR> to any port 8000 proto tcp
    ```
  - `firewalld` (RHEL/Fedora/Rocky):
    ```bash
    sudo firewall-cmd --permanent --add-port=30080/tcp
    sudo firewall-cmd --permanent --add-port=4789/udp
    sudo firewall-cmd --permanent --add-port=53/udp
    sudo firewall-cmd --permanent --add-port=8000/tcp
    sudo firewall-cmd --reload
    ```
- **WireGuard configuration file**: A valid WireGuard config (e.g., `wg-proton.conf` exported from ProtonVPN or another WireGuard provider) containing `[Interface]` (`PrivateKey`, `Address`, `DNS`) and `[Peer]` (`PublicKey`, `AllowedIPs`, `Endpoint`):
  ```bash
  grep -E '^\[(Interface|Peer)\]|^(PrivateKey|Address|PublicKey|Endpoint)' ./wg-proton.conf \
    | sed 's/PrivateKey = .*/PrivateKey = <redacted>/'
  ```
- **Storage & host downloads directory**:
  - A default Kubernetes `StorageClass` for the two PVCs (`kubetorrent-portal-data` 1Gi and `kubetorrent-configs` 5Gi). `./scripts/configure.sh` will automatically detect a default StorageClass, prompt you to mark an existing one as default, or install Rancher `local-path-provisioner` v0.0.30 if none exist:
    ```bash
    kubectl get storageclass
    # Optional: mark an existing StorageClass as default
    kubectl patch storageclass <STORAGECLASS_NAME> \
      -p '{"metadata":{"annotations":{"storageclass.kubernetes.io/is-default-class":"true"}}}'
    ```
  - Pre-create the host downloads directory (default `/srv/kubetorrent/downloads`) with `1000:1000` ownership so `qbittorrent` (`PUID=1000`, `PGID=1000`) can write files without permission errors:
    ```bash
    sudo mkdir -p /srv/kubetorrent/downloads
    sudo chown -R 1000:1000 /srv/kubetorrent/downloads
    ```
- **DNS & HTTPS / TLS for Passkeys (WebAuthn)**:
  - WebAuthn Passkeys and secure cookies (`COOKIE_SECURE=true`) require HTTPS (except on `localhost`).
  - Point your domain at the cluster (`dig +short torrent.example.com`) and provide TLS either through your Ingress controller (creating `Secret/kubetorrent-tls`) or an external reverse proxy (Caddy, Nginx, Traefik, Cloudflare Tunnel, etc.) forwarding HTTPS traffic to NodePort `30080`.
- **NetworkPolicy enforcement** (recommended): A CNI that enforces Kubernetes `NetworkPolicy` (Calico, Cilium, or Flannel paired with the lightweight [`kube-network-policies`](https://github.com/kubernetes-sigs/kube-network-policies) DaemonSet; verify via `kubectl get pods -n kube-system`) so `kubetorrent-clients-netpol` restricts client Pod ingress strictly to `kubetorrent-portal` (`8080/TCP`) and `kubetorrent-vpn-gateway` (`8472/UDP` and `4789/UDP` VXLAN).

---

## Production Installation

### 1. Run the Configuration Script

From the repository root, with `kubectl` pointing at your target cluster:

```bash
./scripts/configure.sh
```

The script will:
1. Prompt for your public domain (e.g., `torrent.example.com`) and the path to your WireGuard config (default `./wg-proton.conf`).
2. Generate a random 32-byte hex `SESSION_SECRET` and write `k8s/base/secret-portal.yaml`.
3. Embed your WireGuard config into `k8s/base/secret-wireguard.yaml`.
4. Replace `torrent.example.com` with your domain in `k8s/base/configmap-users.yaml` (`RP_ID`, `RP_ORIGINS`) and `k8s/base/ingress.yaml`.
5. Ensure a default `StorageClass` exists (installing `local-path-provisioner` if needed).
6. Apply all manifests with `kubectl apply -k k8s/base`.

> **Important**: `scripts/configure.sh` modifies `k8s/base/secret-portal.yaml`, `k8s/base/secret-wireguard.yaml`, `k8s/base/configmap-users.yaml`, and `k8s/base/ingress.yaml` in place. Do **not** commit generated secrets back to a public Git repository.

### 2. Configure HTTPS / External Access

Choose one of the two supported entry patterns:

#### Option A: Kubernetes Ingress (`k8s/base/ingress.yaml`)
`kubetorrent-ingress` expects a TLS secret named `kubetorrent-tls` in the `kubetorrent` namespace and sets `nginx.ingress.kubernetes.io/proxy-body-size: "64m"`.

Create the TLS secret manually (or configure your own `cert-manager` `Certificate`/annotation):

```bash
kubectl create secret tls kubetorrent-tls \
  --cert=/path/to/fullchain.pem \
  --key=/path/to/privkey.pem \
  -n kubetorrent
```

If your cluster requires an explicit `ingressClassName` (e.g., `nginx` or `traefik`), add `spec.ingressClassName` to `k8s/base/ingress.yaml` or via a Kustomize overlay.

#### Option B: External Reverse Proxy → NodePort `30080`
`Service/kubetorrent-portal` exposes HTTP on static NodePort `30080`. You can terminate TLS on an external reverse proxy (such as Caddy, Nginx, or HAProxy) for `https://<your-domain>` and proxy to `http://<node-ip>:30080`.

Make sure `RP_ID` and `RP_ORIGINS` in `ConfigMap/kubetorrent-portal-config` match the public HTTPS hostname your browser visits, and allow uploads up to at least `64m` for large `.torrent` files.

### 3. Verify Deployment

```bash
kubectl get pods,svc,pvc,ingress -n kubetorrent
```

Wait for `kubetorrent-vpn-gateway` (`2/2 Running`), `kubetorrent-portal` (`1/1 Running`), and the default client Pods (`kubetorrent-client-alice`, `kubetorrent-client-bob`, each `2/2 Running`) to become ready.

### 4. Secure Default Accounts Immediately

Sign in at `https://<your-domain>/login` with:
- **Username**: `admin`
- **Password**: `changeme-admin`

Immediately go to `/account` to change the `admin` password and register a Passkey. Then open `/admin` to change passwords for or delete the sample `alice` and `bob` accounts.

---

## Local Testing & Development

### Kustomize Local Overlay

For local clusters (`kind`, `minikube`, `k3d`, Docker Desktop) without TLS:

```bash
kubectl apply -k k8s/overlays/local
```

`k8s/overlays/local/kustomization.yaml` merges these overrides into `kubetorrent-portal-config`:
- `RP_ID=localhost`
- `RP_ORIGINS=http://localhost:8080`
- `COOKIE_SECURE=false`
- `HOST_DOWNLOADS_PATH=/tmp/kubetorrent-downloads`

Port-forward the portal to `localhost:8080`:

```bash
kubectl port-forward -n kubetorrent svc/kubetorrent-portal 8080:80
```

Then visit `http://localhost:8080/login`.

> Note: Replace the placeholder keys in `k8s/base/secret-wireguard.yaml` before deploying if you want the VPN gateway healthcheck to pass.

### Running the Portal Binary Locally (Outside Kubernetes)

You can run the portal directly with Go for UI/auth testing. When no in-cluster Kubernetes config is present, the portal automatically falls back to `NoopProvisioner` (user status displays as `local-noop` and no Pods are created):

```bash
cd portal
DATA_DIR=/tmp/kt-portal \
RP_ID=localhost \
RP_ORIGINS=http://localhost:8080 \
COOKIE_SECURE=false \
ADMIN_INITIAL_PASSWORD=dev-admin-pass \
go run .
```

### Running Unit Tests

```bash
cd portal
go test -v ./...
```

---

## Configuration Reference

### Portal Environment Variables

Loaded from `ConfigMap/kubetorrent-portal-config` and `Secret/portal-secret` (defined in `portal/internal/config/config.go`):

| Variable | Default | Description |
| --- | --- | --- |
| `LISTEN_ADDR` | `:8080` | HTTP listen address for the portal server. |
| `DATA_DIR` | `/data/portal` | Directory where the portal stores `users.json` (bcrypt hashes, user IDs, WebAuthn credentials). Backed by `PVC/kubetorrent-portal-data`. |
| `SESSION_SECRET` | *(ephemeral random)* | Secret key used to HMAC-SHA256 sign session cookies. **Must be set in production** (`Secret/portal-secret`); if unset, a random secret is generated on startup and all sessions invalidate on restart. |
| `RP_ID` | `localhost` | WebAuthn Relying Party ID. Must match the effective domain name (e.g., `torrent.example.com`, no scheme or port). |
| `RP_ORIGINS` | `https://<RP_ID>` (or `http(s)://localhost:8080` for `localhost`) | Comma-separated list of allowed WebAuthn origins including scheme and non-default port (e.g., `https://torrent.example.com`). |
| `RP_DISPLAY_NAME` | `KubeTorrent` | Human-readable Relying Party name shown in browser Passkey prompts. |
| `COOKIE_SECURE` | `true` (if `RP_ID != "localhost"`) | Sets the `Secure` attribute on `kubetorrent_session` and `kubetorrent_challenge` cookies (`true`/`1` for HTTPS; `false` only for local HTTP testing). |
| `K8S_NAMESPACE` | `kubetorrent` | Kubernetes namespace in which per-user Deployments, Services, and `kubetorrent-users` ConfigMap live. |
| `GATEWAY_HOST` | `kubetorrent-vpn-gateway.kubetorrent.svc.cluster.local` | DNS hostname of the VPN gateway headless Service. Used both for client `pod-gateway` routing and for querying Gluetun's `:8000/v1/publicip/ip` endpoint. |
| `HOST_DOWNLOADS_PATH` | `/srv/kubetorrent/downloads` | Host directory mounted into client Pods (`hostPath` with `subPath: <user>`). |
| `CONFIGS_PVC_NAME` | `kubetorrent-configs` | Name of the PVC storing per-user qBittorrent configuration (`subPath: <user>`). |
| `POD_GATEWAY_IMAGE` | `ghcr.io/angelnu/pod-gateway:v1.13.0` | Container image used for client `gateway-init` and `gateway-sidecar`. |
| `QBITTORRENT_IMAGE` | `lscr.io/linuxserver/qbittorrent:latest` | Container image used for per-user qBittorrent containers. |
| `NOT_ROUTED_TO_GATEWAY_CIDRS` | `10.0.0.0/8 172.16.0.0/12 192.168.0.0/16` | Space-separated CIDRs bypassed from the VPN tunnel so cluster-internal WebUI traffic works. |
| `VXLAN_ID` | `42` | VXLAN VNI shared between `kubetorrent-vpn-gateway` and client Pods. |
| `VXLAN_IP_NETWORK` | `172.29.0` | First three octets of the VXLAN overlay network (`172.29.0.0/24`). |
| `USERS_CONFIG_PATH` | `/etc/kubetorrent/users.json` | Path to bootstrap user routes JSON file (mounted from `ConfigMap/kubetorrent-users`). |
| `USERS_JSON` | *(unset)* | Inline JSON array of user routes; takes precedence over `USERS_CONFIG_PATH` if set. |
| `ADMIN_USERNAME` | `admin` | Username used if `ADMIN_INITIAL_PASSWORD` is provided. |
| `ADMIN_INITIAL_PASSWORD` | *(unset)* | Optional bootstrap admin password (only creates the admin user if not already present in the store/config). |

### Bootstrap Users (`ConfigMap/kubetorrent-users`)

`users.json` is an array of user route objects:

```json
[
  {
    "username": "admin",
    "initial_password": "changeme-admin",
    "is_admin": true
  },
  {
    "username": "alice",
    "initial_password": "changeme-alice"
  }
]
```

Supported fields: `username`, `initial_password` (used **only** when creating a user that does not yet exist in `/data/portal/users.json`), `is_admin`, `port` (default `8080`), and `backend_url` (defaults to `http://kubetorrent-client-<username>.<namespace>.svc.cluster.local:<port>` for non-admin users).

When an admin creates or deletes users via `/admin`, the portal updates `/data/portal/users.json` and overwrites `ConfigMap/kubetorrent-users` with the current user list (without `initial_password`).

### VPN Gateway Settings (`k8s/base/vpn-gateway-deployment.yaml`)

Key `gluetun` container environment variables:
- `VPN_SERVICE_PROVIDER=custom`, `VPN_TYPE=wireguard` — loads `/gluetun/wireguard/wg0.conf` from `Secret/wireguard-config` (`subPath: wg-proton.conf`).
- `FIREWALL_OUTBOUND_SUBNETS=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16` — allows cluster-internal return traffic through Gluetun's kill-switch firewall.
- `DNS_SERVER=off`, `DOT=off`, `DNS_ADDRESS=1.1.1.1` — disables Gluetun's internal DNS server on port 53 so `pod-gateway`'s `dnsmasq` can bind UDP `53`, while routing upstream DNS lookups to `1.1.1.1` over WireGuard.
- `HEALTH_SERVER_ADDRESS=127.0.0.1:9999` — used by `/gluetun-entrypoint healthcheck` probes.

Key `pod-gateway` environment variables (must stay in sync with `kubetorrent-portal-config` where applicable):
- `VXLAN_ID="42"`, `VXLAN_IP_NETWORK="172.29.0"`, `VXLAN_GATEWAY_FIRST_DYNAMIC_IP="20"`
- `VPN_INTERFACE="tun0"`, `VPN_BLOCK_OTHER_TRAFFIC="true"`
- `VPN_LOCAL_CIDRS` & `NOT_ROUTED_TO_GATEWAY_CIDRS="10.0.0.0/8 172.16.0.0/12 192.168.0.0/16"`
- `DNS_LOCAL_CIDRS="cluster.local"`

---

## Storage & Multi-Node Considerations

| Volume | Type | Default Size / Path | Purpose |
| --- | --- | --- | --- |
| `kubetorrent-portal-data` | PVC (`ReadWriteOnce`) | `1Gi` → `/data/portal` | Persists portal user accounts, bcrypt password hashes, and WebAuthn Passkeys (`users.json`). |
| `kubetorrent-configs` | PVC (`ReadWriteOnce`) | `5Gi` → `/config` (`subPath: <user>`) | Shared PVC storing each user's qBittorrent settings, categories, and `.fastresume` torrent state. |
| `host-downloads` | `hostPath` (`DirectoryOrCreate`) | `/srv/kubetorrent/downloads` (`subPath: <user>`) | Persistent user-segregated downloaded files directly on the host filesystem. |

> **Multi-Node Cluster Caveat**: Because `kubetorrent-configs` is a `ReadWriteOnce` PVC mounted by **every** user's `kubetorrent-client-<user>` Pod and downloads use a node-local `hostPath`, KubeTorrent is designed for single-node clusters or multi-node clusters where all client Pods are pinned to the same node (or backed by a `ReadWriteMany` StorageClass + shared network mount like NFS). If multiple client Pods schedule onto different nodes with an RWO block volume, Pods will fail to attach the volume.

---

## Security & Resource Isolation

- **Per-User Network Isolation**: `NetworkPolicy/kubetorrent-clients-netpol` restricts ingress to pods labeled `app.kubernetes.io/component: client` so only `app.kubernetes.io/component: portal` can connect to `8080/TCP` and only `app.kubernetes.io/component: vpn-gateway` can send VXLAN traffic (`8472/UDP` and `4789/UDP`).
- **RBAC**: `ServiceAccount/kubetorrent-portal` is bound via namespace-scoped `Role/kubetorrent-portal-provisioner` to manage `apps/deployments`, `services`, and only the `kubetorrent-users` `ConfigMap` inside the `kubetorrent` namespace.
- **Session & Credential Security**:
  - Passwords are hashed with `bcrypt` (`DefaultCost`) and require at least 8 characters.
  - Session cookies are `HttpOnly`, `SameSite=Lax`, `Secure` (when `COOKIE_SECURE=true`), and expire after 24 hours.
  - WebAuthn challenges are stored in memory in the portal with a 5-minute TTL (do not scale `kubetorrent-portal` above 1 replica).
- **Resource Limits (Default)**:
  - `kubetorrent-portal`: requests `50m` CPU / `64Mi` RAM; limits `200m` CPU / `128Mi` RAM.
  - `kubetorrent-vpn-gateway`: `wireguard` (`100m`/`64Mi` req, `500m`/`128Mi` lim) + `pod-gateway` (`50m`/`64Mi` req, `500m`/`128Mi` lim).
  - Each `kubetorrent-client-<user>`: `qbittorrent` (`100m`/`150Mi` req, `500m`/`512Mi` lim) + `gateway-sidecar` (`10m`/`16Mi` req, `50m`/`64Mi` lim).
