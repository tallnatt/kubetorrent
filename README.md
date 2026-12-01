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
   - Ensure both modules are loaded and persist across reboots on every node that may schedule KubeTorrent Pods:
     ```bash
     sudo modprobe tun
     sudo modprobe vxlan
     printf "tun\nvxlan\n" | sudo tee /etc/modules-load.d/kubetorrent.conf
     ls -l /dev/net/tun
     ```
2. **Host downloads directory & permissions**:
   - Per-user qBittorrent Pods mount `/srv/kubetorrent/downloads` (`HOST_DOWNLOADS_PATH`) via `hostPath` and run as `PUID=1000` / `PGID=1000`.
   - Pre-create the directory with `1000:1000` ownership on the node so qBittorrent can write downloads without permission errors:
     ```bash
     sudo mkdir -p /srv/kubetorrent/downloads
     sudo chown -R 1000:1000 /srv/kubetorrent/downloads
     ```
3. **Host firewall & port requirements**:
   - **Outbound UDP** to your WireGuard peer endpoint port (typically `51820/UDP`) from the node running `kubetorrent-vpn-gateway`.
   - **Node-to-node** (multi-node clusters): allow `4789/UDP` (VXLAN), `53/UDP` (VPN DNS), and `8000/TCP` (Gluetun control API) between cluster nodes.
   - **Inbound `30080/TCP`** if exposing `Service/kubetorrent-portal` via NodePort to an external reverse proxy (or `80/TCP` & `443/TCP` if using a cluster Ingress controller).

### Cluster & External Requirements

4. **Pod Security / `NET_ADMIN` capability**:
   - Ensure cluster Pod Security Admission allows `NET_ADMIN` capabilities and `hostPath` volumes in the `kubetorrent` namespace (do not enforce the `restricted` Pod Security Standard on `kubetorrent`).
5. **Storage layout (single-node vs. multi-node)**:
   - `kubetorrent-configs` is a `ReadWriteOnce` PVC mounted by every user's client Pod (`subPath: <user>`), and downloads use node-local `hostPath`.
   - Single-node clusters work out of the box (`scripts/configure.sh` installs `local-path-provisioner` if no default `StorageClass` exists). Multi-node clusters must either pin all client Pods to one node or use a `ReadWriteMany` `StorageClass` plus shared storage mounted at `/srv/kubetorrent/downloads`.
6. **NetworkPolicy-capable CNI (recommended)**:
   - Use a CNI that enforces Kubernetes `NetworkPolicy` (e.g., Calico or Cilium) so `kubetorrent-clients-netpol` restricts client Pod port `8080` ingress strictly to `kubetorrent-portal`.
7. **DNS & HTTPS / TLS termination**:
   - Point your domain (e.g., `torrent.example.com`) to your Ingress controller or external reverse proxy.
   - WebAuthn Passkeys and `COOKIE_SECURE=true` require HTTPS: either create `Secret/kubetorrent-tls` in the `kubetorrent` namespace for `Ingress/kubetorrent-ingress`, or terminate TLS on an external reverse proxy forwarding to NodePort `30080` (with at least a `64m` max upload body size for `.torrent` files).
8. **WireGuard config & operator CLI tools**:
   - Have your WireGuard configuration file (e.g., `wg-proton.conf`) ready.
   - Ensure `kubectl` (with cluster-admin/namespace access) and `openssl` are installed on the machine running `./scripts/configure.sh`.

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
