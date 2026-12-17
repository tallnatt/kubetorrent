# KubeTorrent

Multi-user BitTorrent web client setup for Kubernetes featuring:

- **Single WireGuard Gateway Tunnel**: A dedicated `kubetorrent-vpn-gateway` Pod runs `gluetun` (WireGuard + kill-switch) and `pod-gateway` (VXLAN router). Each user's `qbittorrent` Pod routes all external peer/tracker/DHT traffic through this single WireGuard tunnel while keeping cluster-internal WebUI traffic off the VPN.
- **Separate Login Landing Page (Password + Passkey / WebAuthn)**: `kubetorrent-portal` runs outside the WireGuard tunnel, serves `/login` (Username/Password + Passkey sign-in) and `/account` (Passkey registration & password management), and reverse-proxies authenticated users to their own `kubetorrent-client-<user>` Pod.
- **Admin Console (`/admin`) with Zero-Downtime Pod Provisioning**: Admins can create/delete users (automatically provisioning or removing their isolated `Deployment` and `Service` via Kubernetes API without restarting other users' Pods), reset passwords, and revoke Passkeys.
- **Persistent & User-Segregated Downloads on Host Storage**: Each user's qBittorrent config/resume state is stored on the `kubetorrent-configs` PVC (`subPath: <user>`), and downloaded files are stored on the host at `/srv/kubetorrent/downloads/<user>` (`hostPath` with `subPath: <user>`).

## Architecture

```text
Browser (HTTPS)
   │
   ▼
Ingress ──▶ kubetorrent-portal (outside WireGuard)
               │  • /login   (Password + Passkey)
               │  • /account (Manage Passkeys & Password)
               │  • /admin   (Provision/Delete User Pods)
               │  • /*       (Reverse proxy to user's Pod :8080)
               ▼
   ┌───────────────────────────┬───────────────────────────┐
   ▼                           ▼                           ▼
kubetorrent-client-alice    kubetorrent-client-bob    (provisioned via /admin)
(hostPath/alice)            (hostPath/bob)
   │                           │
   └───────────┬───────────────┘  (VXLAN UDP 4789)
               ▼
      kubetorrent-vpn-gateway (gluetun WireGuard + pod-gateway)
               │
               ▼ (all external torrent traffic via wg0)
           Internet
```

## Prerequisites

Complete these node and cluster setup steps before deploying KubeTorrent (they are not automated by `k8s/base` or `scripts/configure.sh`):

### Kubernetes Node Requirements

1. **Kernel modules (`tun` and `vxlan`)**:
   - `kubetorrent-vpn-gateway` mounts `/dev/net/tun` as a character device, and `pod-gateway` creates VXLAN interfaces on both the gateway and client Pods.
   - Load and persist both modules on every node that may schedule KubeTorrent Pods:
     ```bash
     sudo modprobe tun
     sudo modprobe vxlan
     printf "tun\nvxlan\n" | sudo tee /etc/modules-load.d/kubetorrent.conf
     lsmod | grep -E '^(tun|vxlan)'
     ls -l /dev/net/tun
     ```
2. **Host downloads directory & permissions**:
   - Per-user qBittorrent Pods mount `/srv/kubetorrent/downloads` (`HOST_DOWNLOADS_PATH`) via `hostPath` and run as `PUID=1000` / `PGID=1000`.
   - Pre-create the directory with `1000:1000` ownership on the node:
     ```bash
     sudo mkdir -p /srv/kubetorrent/downloads
     sudo chown -R 1000:1000 /srv/kubetorrent/downloads
     ```
3. **Host firewall & port requirements**:
   - Open inbound `30080/TCP` (for NodePort behind an external reverse proxy) or `80/TCP` & `443/TCP` (for cluster Ingress), outbound WireGuard UDP (typically `51820/UDP`), and node-to-node `4789/UDP` (VXLAN), `53/UDP` (VPN DNS), and `8000/TCP` (Gluetun control API) on multi-node clusters.
   - **UFW (Ubuntu/Debian)**:
     ```bash
     # Portal access (use 80/tcp & 443/tcp instead if using Kubernetes Ingress)
     sudo ufw allow 30080/tcp
     # Outbound WireGuard tunnel (only needed if outbound traffic is restricted)
     sudo ufw allow out 51820/udp
     # Multi-node clusters: pod-gateway VXLAN, VPN DNS, and Gluetun HTTP control API
     sudo ufw allow from <NODE_SUBNET_CIDR> to any port 4789 proto udp
     sudo ufw allow from <NODE_SUBNET_CIDR> to any port 53 proto udp
     sudo ufw allow from <NODE_SUBNET_CIDR> to any port 8000 proto tcp
     ```
   - **firewalld (RHEL/Fedora/Rocky)**:
     ```bash
     sudo firewall-cmd --permanent --add-port=30080/tcp
     sudo firewall-cmd --permanent --add-port=4789/udp
     sudo firewall-cmd --permanent --add-port=53/udp
     sudo firewall-cmd --permanent --add-port=8000/tcp
     sudo firewall-cmd --reload
     ```

### Cluster & External Requirements

4. **Pod Security / `NET_ADMIN` capability**:
   - Ensure Pod Security Admission allows `NET_ADMIN` capabilities and `hostPath` volumes in the `kubetorrent` namespace:
     ```bash
     kubectl create namespace kubetorrent --dry-run=client -o yaml | kubectl apply -f -
     kubectl label namespace kubetorrent \
       pod-security.kubernetes.io/enforce=privileged \
       pod-security.kubernetes.io/audit=privileged \
       pod-security.kubernetes.io/warn=privileged \
       --overwrite
     ```
5. **Storage layout (single-node vs. multi-node)**:
   - `kubetorrent-configs` is a `ReadWriteOnce` PVC mounted by every user's client Pod (`subPath: <user>`), and downloads use node-local `hostPath`.
   - Verify a default `StorageClass` exists (if none exists, `./scripts/configure.sh` will install `local-path-provisioner` automatically):
     ```bash
     kubectl get storageclass
     # Optional: mark an existing StorageClass as default
     kubectl patch storageclass <STORAGECLASS_NAME> \
       -p '{"metadata":{"annotations":{"storageclass.kubernetes.io/is-default-class":"true"}}}'
     ```
   - On multi-node clusters, either pin all client Pods to one node or configure a `ReadWriteMany` `StorageClass` plus shared storage (e.g., NFS) mounted at `/srv/kubetorrent/downloads` on every node.
6. **NetworkPolicy-capable CNI (recommended)**:
   - Verify your cluster CNI enforces Kubernetes `NetworkPolicy` (e.g., Calico, Cilium, or Flannel paired with the lightweight [`kube-network-policies`](https://github.com/kubernetes-sigs/kube-network-policies) DaemonSet; Flannel alone does not enforce `NetworkPolicy`) so `kubetorrent-clients-netpol` restricts client Pod ingress strictly to `kubetorrent-portal` (`8080/TCP`) and `kubetorrent-vpn-gateway` (`8472/UDP` and `4789/UDP` VXLAN):
     ```bash
     kubectl get pods -n kube-system
     ```
7. **DNS & HTTPS / TLS termination**:
   - Point your domain (e.g., `torrent.example.com`) to your Ingress controller or external reverse proxy, and verify DNS resolution:
     ```bash
     dig +short torrent.example.com
     ```
   - WebAuthn Passkeys and `COOKIE_SECURE=true` require HTTPS. If using `Ingress/kubetorrent-ingress`, create `Secret/kubetorrent-tls`:
     ```bash
     kubectl create secret tls kubetorrent-tls \
       --cert=/path/to/fullchain.pem \
       --key=/path/to/privkey.pem \
       -n kubetorrent \
       --dry-run=client -o yaml | kubectl apply -f -
     ```
   - Alternatively, terminate TLS on an external reverse proxy (Caddy, Nginx, Traefik, etc.) forwarding `https://<your-domain>` to `http://<node-ip>:30080` with at least a `64m` max request body size for `.torrent` uploads.
8. **WireGuard config & operator CLI tools**:
   - On the machine running `./scripts/configure.sh`, verify `kubectl`, `openssl`, and your WireGuard config file (e.g., `wg-proton.conf`):
     ```bash
     kubectl cluster-info
     openssl version
     grep -E '^\[(Interface|Peer)\]|^(PrivateKey|Address|PublicKey|Endpoint)' ./wg-proton.conf \
       | sed 's/PrivateKey = .*/PrivateKey = <redacted>/'
     ```

## Quick Start

### 1. Configure & Deploy

Run the setup script from a machine with `kubectl` access:

```bash
./scripts/configure.sh
```

The script will:
1. Prompt for your domain and path to `wg-proton.conf`.
2. Generate `SESSION_SECRET` (`k8s/base/secret-portal.yaml`) and `k8s/base/secret-wireguard.yaml`.
3. Ensure a default Kubernetes `StorageClass` is configured (installing `local-path-provisioner` if none exist).
4. Apply `k8s/base`.

Provide HTTPS either by creating `Secret/kubetorrent-tls` for `Ingress/kubetorrent-ingress`, or by terminating TLS in an external reverse proxy forwarding to NodePort `30080`. See the [Deployment & Configuration Guide](docs/deployment.md) for details.

For local testing without TLS (`localhost`, `COOKIE_SECURE=false`, `/tmp/kubetorrent-downloads`):

```bash
kubectl apply -k k8s/overlays/local
```

### 2. Provision Users & Register Passkeys

1. Sign in at `/login` with the `admin` account (`changeme-admin` by default — change it immediately at `/account`).
2. Visit `/admin` to create/delete users (each non-admin user automatically gets an isolated `kubetorrent-client-<user>` Pod & Service) or reset passwords/passkeys.
3. Users can sign in at `/login` and visit `/account` to register Passkeys (Touch ID, Windows Hello, YubiKey, etc.).

## Documentation & Support

- [Support & Diagnostic Guide](SUPPORT.md) — How to collect cluster diagnostics and report issues
- [Deployment & Configuration Guide](docs/deployment.md) — Prerequisites, installation, TLS/NodePort setup, environment variables, storage, and security
- [User & Administrator Guide](docs/user-and-admin-guide.md) — Passkeys, `/admin` console, HTTP API reference, backups, and upgrades
- [Troubleshooting Runbook & FAQ](docs/troubleshooting.md) — Solutions for VPN gateway, DNS, Passkeys, `502 Bad Gateway`, PVC, and permission issues

## Running Portal Tests

```bash
cd portal
go test -v ./...
```
