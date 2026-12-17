# KubeTorrent — Context Handoff

Use this document to resume work seamlessly across Antigravity projects and conversations. Always read `AGENTS.md` alongside this file before making changes.

---

## Current Snapshot

- **Repository**: `tallnatt/kubetorrent` (`main` branch)
- **Last Verified State**: Updated `NetworkPolicy/kubetorrent-clients-netpol` (`k8s/base/networkpolicy.yaml`) to permit VXLAN `8472/UDP` (actual `pod-gateway:v1.13.0` VXLAN `dstport`) and `4789/UDP` from `kubetorrent-vpn-gateway` so enforcing NetworkPolicies does not drop client VPN traffic.
- **CI / Image Pipeline**: `.github/workflows/portal.yml` runs `go test -v ./...` in `portal/` and builds/pushes `ghcr.io/tallnatt/kubetorrent-portal:latest` and `:<sha>` on pushes to `main` touching `portal/**`.

---

## Current Project Status

### Implemented & Working
- **Portal (`portal/`)**:
  - Password (bcrypt) + WebAuthn Passkey (resident/discoverable keys) authentication with 24h HMAC-SHA256 `kubetorrent_session` cookie.
  - Embedded web UI: `/login`, `/account` (password change, Passkey management, admin shortcut button), `/admin` (zero-downtime user provisioning/deletion, password reset, Passkey revocation, live Pod readiness status).
  - Reverse proxy (`/*`) to per-user `kubetorrent-client-<user>:8080` with CSRF header rewriting (`Host`/`Origin`/`Referer`) and direct 42px top bar HTML injection (`#kt-portal-bar`) showing live VPN public IP & ISP from Gluetun (`:8000/v1/publicip/ip`, fallback `ip-api.com`, 60s cache) plus Account and Sign Out links.
  - Startup reconciliation creates missing `Deployment`/`Service` resources for non-admin users; `/admin` create/delete operations keep `ConfigMap/kubetorrent-users` synchronized.
  - Automatic `NoopProvisioner` fallback when running outside a Kubernetes cluster.
- **Kubernetes Manifests (`k8s/base/` & `k8s/overlays/local/`)**:
  - `kubetorrent-vpn-gateway`: `qmcgaw/gluetun:v3.40` + `ghcr.io/angelnu/pod-gateway:v1.13.0` (VXLAN `4789/UDP`, DNS `53/UDP`, Gluetun control API `8000/TCP`).
  - `kubetorrent-portal`: single replica (`Recreate`), `imagePullPolicy: Always`, `Service/kubetorrent-portal` exposed on static `NodePort` `30080` as well as `Ingress/kubetorrent-ingress` (`64m` upload body size, expects `Secret/kubetorrent-tls`).
  - `NetworkPolicy/kubetorrent-clients-netpol`: restricts client Pod ingress strictly to `kubetorrent-portal` (`8080/TCP`) and `kubetorrent-vpn-gateway` (`8472/UDP` and `4789/UDP` for VXLAN).
  - `Role/kubetorrent-portal-provisioner`: namespace-scoped permissions for `deployments`, `services`, and `configmaps` (`kubetorrent-users`).
- **Setup & Documentation**:
  - `scripts/configure.sh` configures domain, generates `SESSION_SECRET`, embeds `wg-proton.conf`, ensures a default `StorageClass` (installing `local-path-provisioner` v0.0.30 if none exist), and applies `k8s/base`.
  - Complete docs in `README.md`, `SUPPORT.md`, `docs/deployment.md`, `docs/user-and-admin-guide.md`, and `docs/troubleshooting.md` (including runnable node/cluster prerequisite commands).

---

## Key Architectural Decisions (Do Not Re-Litigate Without User Request)

| Decision | Rationale / History |
| --- | --- |
| **Pod-per-user + VXLAN gateway (`pod-gateway` v1.13.0)** | Isolates each user's qBittorrent instance while routing all external torrent traffic through a single WireGuard tunnel with zero-downtime user additions/removals (`0376f32`). |
| **Write `/config/settings.sh` explicitly in gateway & client Pod commands** | `pod-gateway:v1.13.0` requires explicit entrypoint scripts (`/bin/gateway_init.sh`, `/bin/gateway_sidecar.sh`, `/bin/client_init.sh`, `/bin/client_sidecar.sh`) and `/config/settings.sh` so VXLAN and DNS env vars are not lost (`e52b106`, `290c90c`). |
| **Disable Gluetun internal DNS (`DNS_SERVER=off`, `DOT=off`, `DNS_ADDRESS=1.1.1.1`)** | Prevents port `53` collision with `pod-gateway`'s `dnsmasq` while forwarding external DNS through WireGuard (`316f029`, `f40c711`). |
| **Set `ndots: "1"` on client Pods** | Fixes external tracker/domain resolution in Alpine/musl + qBittorrent through `pod-gateway` (`6ac5694`). |
| **Direct HTML injection of 42px top bar + `#desktop` flex layout** | Replaced an earlier `<iframe>` wrapper (`1c58559` → `c4f947a`) and fixed status-bar overlap with qBittorrent's "Search plugins" button (`eb186f7`). |
| **Expose portal on static `NodePort` `30080`; no Certbot CronJob or OKD overlay** | OpenShift/OKD overlay (`f902ef6`) and Certbot CronJob (`385b152`) were intentionally removed to keep manifests simple; TLS is handled via `Secret/kubetorrent-tls` or an external reverse proxy forwarding to `:30080` (`265a28a`). |

---

## Known Caveats & Operational Notes

- **Single-node / RWO storage constraint**: `kubetorrent-configs` is a `ReadWriteOnce` PVC mounted by every `kubetorrent-client-<user>` Pod (`subPath: <user>`), and downloads use node-local `hostPath` (`/srv/kubetorrent/downloads`). Multi-node clusters must pin client Pods to one node or use an RWX `StorageClass` + shared filesystem (e.g., NFS).
- **Host downloads ownership**: `qbittorrent` runs as `PUID=1000` / `PGID=1000`, while `init-qbittorrent-config` (`busybox`) runs as root when creating missing subdirectories. Nodes should pre-create `/srv/kubetorrent/downloads` owned by `1000:1000`.
- **Existing client Deployments are not mutated on portal restart**: `ProvisionUser` skips `AlreadyExists` errors (`portal/internal/k8s/provisioner.go`). When a code change updates the client Pod template, operators must delete existing `kubetorrent-client-<user>` Deployments and restart `kubetorrent-portal` to recreate them (PVC and host downloads are preserved).
- **Portal Go toolchain**: `portal/go.mod` specifies `go 1.27.4` and `portal/Dockerfile` sets `GOTOOLCHAIN=auto` on `golang:1.24-alpine`. Local `go test` may download the matching Go toolchain if not preinstalled.

---

## Open / Next Tasks

- *(None currently tracked — repository is in a clean, stable baseline ready for the next feature, fix, or deployment task.)*

---

## Handoff Update Protocol

When finishing meaningful work in any Antigravity project, update this file before committing/pushing:
1. Update **Current Snapshot** with the latest branch/commit context and test verification results.
2. Add any new features, manifest changes, or bug fixes under **Current Project Status** and **Key Architectural Decisions**.
3. Record any unfinished work, follow-up items, or blockers under **Open / Next Tasks** with exact file paths and next commands to run.
4. Keep entries concise and factual; never include secrets, tokens, or real production credentials.
