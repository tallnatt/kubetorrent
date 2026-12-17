---
description: KubeTorrent project architecture, invariants, agent behavior rules, and context handoff workflow.
---

# KubeTorrent — Agent Guidelines

KubeTorrent is a multi-user BitTorrent web client for Kubernetes consisting of a Go authentication/provisioning portal (`portal/`), Kustomize manifests (`k8s/`), an interactive cluster setup script (`scripts/configure.sh`), and operator documentation (`docs/`).

## Session Startup & Context Handoff

1. Read `HANDOFF.md` at the start of every new conversation or Antigravity project to pick up current status, recent decisions, known caveats, and any pending tasks.
2. Before concluding significant work (or when asked to hand off), update `HANDOFF.md` and follow the `context-handoff` skill in `.agents/skills/context-handoff/SKILL.md`.

## Repository Layout

- `portal/` — Go HTTP portal (`github.com/tallnatt/kubetorrent/portal`):
  - `main.go` — HTTP routing, password + WebAuthn Passkey auth, `/admin` API, startup user Pod reconciliation, Gluetun VPN IP/ISP lookup (60s cache).
  - `main_test.go` — End-to-end HTTP + fake Kubernetes client tests.
  - `internal/config/config.go` — Environment variable and `users.json` loading.
  - `internal/store/store.go` — JSON-backed user, bcrypt password, and WebAuthn credential store (`/data/portal/users.json`).
  - `internal/auth/` — HMAC-SHA256 session cookies (`kubetorrent_session`), in-memory 5-minute WebAuthn challenges (`kubetorrent_challenge`), WebAuthn setup (resident/discoverable keys required).
  - `internal/k8s/provisioner.go` — Per-user `Deployment` + `ClusterIP` `Service` provisioning (`kubetorrent-client-<user>`), `ConfigMap/kubetorrent-users` syncing, and `NoopProvisioner` fallback when running outside Kubernetes.
  - `internal/proxy/proxy.go` — Reverse proxy to each user's qBittorrent Pod, CSRF header rewriting (`Host`/`Origin`/`Referer`), and 42px top navigation bar HTML injection.
  - `internal/web/` — Embedded static HTML/CSS assets (`login.html`, `account.html`, `admin.html`, `styles.css`).
  - `Dockerfile` — Multi-stage Alpine build (`CGO_ENABLED=0`, non-root UID `10001`).
- `k8s/base/` — Production Kustomize manifests (`namespace: kubetorrent`).
- `k8s/overlays/local/` — Local HTTP/localhost testing overlay (`COOKIE_SECURE=false`, `HOST_DOWNLOADS_PATH=/tmp/kubetorrent-downloads`).
- `scripts/configure.sh` — Interactive setup script (domain replacement, secret generation, default StorageClass check/install, `kubectl apply -k k8s/base`).
- `.github/workflows/portal.yml` — Runs `go test -v ./...` on PRs/pushes touching `portal/**` and publishes `ghcr.io/tallnatt/kubetorrent-portal:latest` + `:<sha>` on pushes to `main`.
- `README.md`, `SUPPORT.md`, `docs/deployment.md`, `docs/user-and-admin-guide.md`, `docs/troubleshooting.md` — User, admin, deployment, and troubleshooting documentation.

## Critical Architectural Invariants

Do **not** break these invariants without explicit user confirmation:

1. **Single-Replica Portal (`replicas: 1`, `strategy.type: Recreate`)**:
   - `kubetorrent-portal` persists `/data/portal/users.json` on a `ReadWriteOnce` PVC (`kubetorrent-portal-data`) and stores WebAuthn challenges in memory. Never scale above 1 replica unless storage and challenge state are redesigned to be shared.
2. **VPN Gateway (`gluetun` + `pod-gateway:v1.13.0`)**:
   - `k8s/base/vpn-gateway-deployment.yaml` must keep `DNS_SERVER=off`, `DOT=off`, and `DNS_ADDRESS=1.1.1.1` on `wireguard` (`gluetun`) so `pod-gateway`'s `dnsmasq` can bind UDP port `53` without conflict.
   - Both gateway (`vpn-gateway-deployment.yaml`) and client (`portal/internal/k8s/provisioner.go`) containers write `/config/settings.sh` from env vars before calling explicit `pod-gateway` scripts (`/bin/gateway_init.sh`, `/bin/gateway_sidecar.sh`, `/bin/client_init.sh`, `/bin/client_sidecar.sh`). Preserve this pattern.
   - `VXLAN_ID` (`42`), `VXLAN_IP_NETWORK` (`172.29.0`), and `NOT_ROUTED_TO_GATEWAY_CIDRS` (`10.0.0.0/8 172.16.0.0/12 192.168.0.0/16`) must stay synchronized between `k8s/base/vpn-gateway-deployment.yaml`, `k8s/base/configmap-users.yaml`, and `portal/internal/config/config.go`.
   - `Service/kubetorrent-vpn-gateway` must remain headless (`clusterIP: None`) exposing `4789/UDP` (VXLAN), `53/UDP` (DNS), and `8000/TCP` (Gluetun HTTP control API for the portal's VPN IP/ISP bar).
   - Client Pods provisioned by `portal/internal/k8s/provisioner.go` must keep `dnsConfig.options: [{name: "ndots", value: "1"}]` so Alpine/musl and qBittorrent resolve external tracker domains properly.
3. **qBittorrent Reverse Proxy & Top Bar Injection**:
   - Inject `#kt-portal-bar` directly into the proxied `/` HTML response (do **not** revert to an `<iframe>` wrapper).
   - Keep the `#desktop` flex column CSS layout so qBittorrent's bottom "Search plugins" button clears the status bar.
   - Keep `Host`, `Origin`, and `Referer` rewriting plus `Accept-Encoding` stripping on `/` in `portal/internal/proxy/proxy.go`.
4. **Zero-Downtime Provisioning, RBAC & Network Isolation**:
   - Each non-admin user gets `Deployment/kubetorrent-client-<user>` and `Service/kubetorrent-client-<user>` (reconciled on startup and managed via `/admin`).
   - Creating or deleting a user must sync `ConfigMap/kubetorrent-users` (requires `configmaps` `resourceNames: ["kubetorrent-users"]` in `k8s/base/rbac-portal.yaml`).
   - Deleting a user intentionally preserves `/srv/kubetorrent/downloads/<user>` and `kubetorrent-configs` PVC data to prevent accidental data loss.
   - Preserve labels `app.kubernetes.io/component: portal` and `app.kubernetes.io/component: client` so `NetworkPolicy/kubetorrent-clients-netpol` continues to restrict port `8080` ingress strictly to the portal.
5. **Intentionally Excluded / Reverted Features**:
   - Do **not** re-introduce the removed OpenShift/OKD overlay or the in-cluster Certbot/Let's Encrypt CronJob unless explicitly requested. TLS is provided either via `Secret/kubetorrent-tls` on `Ingress/kubetorrent-ingress` or an external reverse proxy targeting static `NodePort` `30080`.

## Development, Testing & Verification

- **Run portal unit tests** (required before committing any Go changes):
  ```bash
  cd portal
  go test -v ./...
  ```
- **Run portal locally outside Kubernetes** (auto-falls back to `NoopProvisioner`):
  ```bash
  cd portal
  DATA_DIR=/tmp/kt-portal RP_ID=localhost RP_ORIGINS=http://localhost:8080 \
    COOKIE_SECURE=false ADMIN_INITIAL_PASSWORD=dev-admin-pass go run .
  ```
- **Validate Kustomize manifests** (when `kubectl` or `kustomize` is available):
  ```bash
  kubectl kustomize k8s/base >/dev/null
  kubectl kustomize k8s/overlays/local >/dev/null
  ```
- **Container image publishing**: Pushing changes under `portal/**` to `main` triggers `.github/workflows/portal.yml`, which tests and pushes `ghcr.io/tallnatt/kubetorrent-portal:latest`. `k8s/base/portal-deployment.yaml` sets `imagePullPolicy: Always`.

## Git & Secrets Hygiene

- `scripts/configure.sh` modifies `k8s/base/secret-portal.yaml`, `k8s/base/secret-wireguard.yaml`, `k8s/base/configmap-users.yaml`, and `k8s/base/ingress.yaml` in place.
- **Never commit** real `SESSION_SECRET` values, real WireGuard private keys/configs, or private production domain names. Tracked `k8s/base/` files must retain placeholder values (`torrent.example.com`, `REPLACE_WITH_*`).
- When changing environment variables, API routes, ports, manifests, or operational behavior, update the corresponding docs (`README.md`, `docs/deployment.md`, `docs/user-and-admin-guide.md`, `docs/troubleshooting.md`, `SUPPORT.md`) and `HANDOFF.md` in the same change.
