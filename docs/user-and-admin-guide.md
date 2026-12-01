# User & Administrator Guide

This guide covers day-to-day usage for end users as well as user lifecycle management, API endpoints, backups, and upgrades for KubeTorrent administrators.

---

## End-User Guide

### Signing In (`/login`)

KubeTorrent supports two sign-in methods:

1. **Username & Password**: Enter your username and password and click **Sign in with Password**.
2. **Passkey (WebAuthn)**:
   - **Discoverable (usernameless) sign-in**: Leave the Username field empty and click **Sign in with Passkey**. Your browser/authenticator (Touch ID, Face ID, Windows Hello, YubiKey, 1Password, etc.) will prompt you to pick a saved KubeTorrent Passkey.
   - **Username-assisted sign-in**: Enter your username first and click **Sign in with Passkey** to restrict the prompt to Passkeys registered for that account.

After signing in:
- **Standard users** are redirected to `/` (their isolated qBittorrent WebUI).
- **Admin-only users** (no torrent Pod) are redirected to `/admin`.
- Sessions remain valid for **24 hours** via the `kubetorrent_session` cookie.

### Managing Your Account & Passkeys (`/account`)

Click **Account** in the top navigation bar (or visit `/account`) to:

- **Register a Passkey**:
  1. Enter an optional label (e.g., `MacBook TouchID` or `YubiKey 5C`). If left blank, KubeTorrent names it `Passkey 1`, `Passkey 2`, etc.
  2. Click **Register Passkey** and complete your browser's biometric or security-key prompt.
  3. KubeTorrent requires **resident (discoverable) credentials** with preferred user verification, so you can sign in without typing a username.
- **Remove a Passkey**: Click **Remove** next to any listed Passkey.
- **Change Password**: Enter a new password (minimum **8 characters**) and click **Update Password**.
- **Sign Out**: Click **Sign Out** in the top-right corner of `/account` or in the qBittorrent top bar (which hits `/logout` and redirects to `/login`).

### Using qBittorrent WebUI (`/`)

Once signed in, KubeTorrent reverse-proxies `/` directly to your private `kubetorrent-client-<user>` Pod and injects a 42px dark header bar at the top of the page:

- **VPN Status Indicator (left)**: Displays `KubeTorrent - <VPN Public IP> (<ISP>)` when Gluetun's HTTP control server is reachable. This confirms the exit IP address used by your torrent traffic (refreshed every 60 seconds). If it shows only `KubeTorrent`, see [Troubleshooting](troubleshooting.md#top-bar-shows-kubetorrent-without-vpn-ip-or-isp).
- **Account & Sign Out buttons (right)**: Quick links to `/account` and `/logout`.
- **Download Locations**:
  - Completed downloads save to `/downloads` inside qBittorrent, which maps to `/srv/kubetorrent/downloads/<your-username>` on the host.
  - Incomplete transfers use `/downloads/.incomplete` by default.
  - Users cannot see or access other users' downloads or qBittorrent state.
- **Uploading `.torrent` Files**: The default Ingress configuration allows request bodies up to `64m` (`nginx.ingress.kubernetes.io/proxy-body-size: "64m"`).

---

## Administrator Guide

### Initial Admin Setup

By default, `k8s/base/configmap-users.yaml` bootstraps three accounts:

| Username | Default Password | Role | Torrent Pod |
| --- | --- | --- | --- |
| `admin` | `changeme-admin` | Admin | No |
| `alice` | `changeme-alice` | Standard user | `kubetorrent-client-alice` |
| `bob` | `changeme-bob` | Standard user | `kubetorrent-client-bob` |

Immediately after deployment:
1. Sign in as `admin` and open `/account` to set a strong password and register at least one Passkey.
2. Open `/admin` and delete or reset the passwords of `alice` and `bob` if you do not intend to use those sample accounts.

### Admin Console (`/admin`)

Only users with `is_admin: true` can access `/admin` and `/admin/api/*` (standard users receive `403 Forbidden`).

#### Provisioning a New User
1. Enter a **Username** matching `^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$` (1–32 lowercase letters, digits, or internal hyphens — DNS-label safe for Kubernetes resource names).
2. Enter an **Initial password** (minimum 8 characters).
3. Optionally check **Admin only (no torrent Pod)** to create an administrator account without provisioning a qBittorrent Pod.
4. Click **Provision User**.

For non-admin users, KubeTorrent automatically:
- Saves the user to `/data/portal/users.json`.
- Creates `Deployment/kubetorrent-client-<user>` and `Service/kubetorrent-client-<user>` via the Kubernetes API with **zero downtime** for existing users.
- Rolls back the user record if Kubernetes provisioning fails.
- Updates `ConfigMap/kubetorrent-users` so the user list remains in sync.

#### Monitoring Pod Status
Each non-admin user row displays live readiness from their Deployment:
- `1/1 ready` — Client Pod is running and passing its TCP port `8080` readiness probe.
- `0/1 ready` — Pod is starting, pulling images, waiting for `gateway-init`, or unhealthy.
- `missing` — Deployment was deleted outside the portal (restarting `kubetorrent-portal` will reconcile missing Deployments for all configured non-admin users).
- `local-noop` — Portal is running outside a Kubernetes cluster with `NoopProvisioner`.

#### Resetting Passwords & Revoking Passkeys
- **Reset Password**: Sets a new password (min 8 chars) for any user.
- **Revoke Passkeys**: Removes all registered WebAuthn credentials for a user (useful if a device or security key is lost). Note that active session cookies remain valid until they expire (up to 24 hours) unless `SESSION_SECRET` is rotated.

#### Deleting a User
- Admins cannot delete their own account.
- Deleting a user removes their `Deployment` and `Service`, removes their account from `/data/portal/users.json`, and updates `ConfigMap/kubetorrent-users`.
- **Data preservation**: Deleting a user intentionally **preserves** their downloaded files at `/srv/kubetorrent/downloads/<user>` and their qBittorrent config directory on `PVC/kubetorrent-configs` (`subPath: <user>`). To permanently purge a deleted user's files, remove them manually:

```bash
# On the host node (removes downloaded files)
rm -rf /srv/kubetorrent/downloads/<user>

# Optional: remove qBittorrent config subdirectory inside the kubetorrent-configs PVC
# Mount the PVC in a temporary maintenance Pod and remove /config/<user>
```

---

## Portal HTTP API Reference

All JSON endpoints accept and return `application/json` (errors return `{"error": "<message>"}`).

### Public & Health Endpoints

| Method & Path | Auth | Description |
| --- | --- | --- |
| `GET /healthz` | None | Liveness/readiness probe; returns `200 ok`. |
| `GET /login` | None | Login page (redirects to `/` if already signed in). |
| `GET /logout` | None | Clears `kubetorrent_session` cookie and redirects to `/login`. |
| `POST /auth/login` | None | Password login (`{"username", "password"}`) → `{"redirect": "/" \| "/admin"}`. |
| `POST /auth/passkey/login/begin` | None | Starts WebAuthn login (`{"username": ""}` for discoverable, or specific username). Sets `kubetorrent_challenge` cookie. |
| `POST /auth/passkey/login/finish` | Challenge cookie | Verifies WebAuthn assertion and sets `kubetorrent_session` cookie. |

### Authenticated User Endpoints

| Method & Path | Auth | Description |
| --- | --- | --- |
| `GET /account` | Session | Account & Passkey management UI. |
| `GET /auth/me` | Session | Returns `{"username", "is_admin", "passkeys": [...]}`. |
| `POST /auth/logout` | Session | Clears `kubetorrent_session` cookie; returns `{"status": "signed out"}`. |
| `POST /auth/password` | Session | Updates caller's password (`{"password": "..."}`, min 8 chars). |
| `POST /auth/passkey/register/begin` | Session | Starts WebAuthn Passkey registration. |
| `POST /auth/passkey/register/finish?name=<label>` | Session + Challenge | Completes Passkey registration and stores credential. |
| `POST /auth/passkey/delete` | Session | Deletes one Passkey (`{"id": "<base64url-cred-id>"}`). |
| `/*` (catch-all) | Session | Reverse-proxies to the user's qBittorrent Pod (admin-only users redirect to `/admin`). |

### Admin Endpoints (`is_admin: true` required)

| Method & Path | Description |
| --- | --- |
| `GET /admin` | Admin Console HTML UI. |
| `GET /admin/api/users` | Lists all users with `is_admin`, `is_self`, `passkey_count`, and `pod_status`. |
| `POST /admin/api/users` | Creates user (`{"username", "password", "is_admin"}`), provisions Deployment/Service (if non-admin), syncs ConfigMap. Returns `201`. |
| `DELETE /admin/api/users/{username}` | Deletes user's Deployment/Service, removes user from store, syncs ConfigMap. |
| `POST /admin/api/users/{username}/password` | Resets a user's password (`{"password": "..."}`). |
| `POST /admin/api/users/{username}/passkeys/revoke` | Revokes all Passkeys for `{username}`. |

---

## Backup, Restore & Maintenance

### What to Back Up

| Asset | Location | Criticality |
| --- | --- | --- |
| Portal user database & Passkeys | `PVC/kubetorrent-portal-data` → `/data/portal/users.json` | **High** — losing this deletes all password hashes and Passkey registrations. |
| qBittorrent configs & `.fastresume` state | `PVC/kubetorrent-configs` → `/config/<user>` | **High** — preserves active torrents, categories, and qBittorrent preferences. |
| Downloaded media/files | Host `/srv/kubetorrent/downloads/<user>` | **High** — user payload data. |
| WireGuard config & session secret | `Secret/wireguard-config`, `Secret/portal-secret` | **Medium** — can be regenerated, though rotating `SESSION_SECRET` signs out all users. |

Quick backup of `/data/portal/users.json`:

```bash
PORTAL_POD=$(kubectl get pod -n kubetorrent -l app.kubernetes.io/name=kubetorrent-portal -o jsonpath='{.items[0].metadata.name}')
kubectl cp "kubetorrent/${PORTAL_POD}:/data/portal/users.json" ./users.json.bak
```

### Rotating WireGuard Configuration

```bash
kubectl create secret generic wireguard-config \
  --from-file=wg-proton.conf=./wg-proton.conf \
  -n kubetorrent \
  --dry-run=client -o yaml | kubectl apply -f -

kubectl rollout restart deployment/kubetorrent-vpn-gateway -n kubetorrent
```

Wait for `kubetorrent-vpn-gateway` to become ready, then restart user client Pods if their VXLAN session does not automatically reconnect:

```bash
kubectl rollout restart deployment -n kubetorrent -l app.kubernetes.io/component=client
```

### Rotating `SESSION_SECRET` (Force Global Sign-Out)

```bash
NEW_SECRET="$(openssl rand -hex 32)"
kubectl create secret generic portal-secret \
  --from-literal=SESSION_SECRET="$NEW_SECRET" \
  -n kubetorrent \
  --dry-run=client -o yaml | kubectl apply -f -

kubectl rollout restart deployment/kubetorrent-portal -n kubetorrent
```

### Upgrading KubeTorrent

`kubetorrent-portal` uses `image: ghcr.io/tallnatt/kubetorrent-portal:latest` with `imagePullPolicy: Always`. To pull the latest portal build published by GitHub Actions (`.github/workflows/portal.yml`):

```bash
kubectl rollout restart deployment/kubetorrent-portal -n kubetorrent
kubectl rollout status deployment/kubetorrent-portal -n kubetorrent
```

To upgrade manifests after pulling updates from Git:

```bash
git pull
# Re-apply your customized k8s/base (or your own Kustomize overlay)
kubectl apply -k k8s/base
```

> Note: Existing user `Deployment` manifests created earlier by the provisioner are not overwritten automatically by `ProvisionUser` (`IsAlreadyExists` is skipped). If a KubeTorrent update changes the client Pod template (such as `POD_GATEWAY_IMAGE`, `QBITTORRENT_IMAGE`, or `dnsConfig`), delete and let the portal recreate the user Deployment (restart `kubetorrent-portal` after deleting the `Deployment` — `PVC` and `hostPath` data are preserved).
