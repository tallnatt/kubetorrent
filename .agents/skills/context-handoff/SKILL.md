---
name: context-handoff
description: >-
  Use this skill when preparing a context handoff, wrapping up work in KubeTorrent,
  or syncing project state so another Antigravity project or conversation can resume
  seamlessly.
---

# KubeTorrent Context Handoff

Follow this checklist whenever finishing a unit of work or preparing a handoff for another Antigravity project.

## Steps

1. **Verify portal tests pass** (whenever files under `portal/` were touched or before a release):
   ```bash
   cd portal
   go test -v ./...
   ```

2. **Check Kustomize manifests** (whenever files under `k8s/` were touched and `kubectl` is available):
   ```bash
   kubectl kustomize k8s/base >/dev/null
   kubectl kustomize k8s/overlays/local >/dev/null
   ```

3. **Audit git diff for secret or domain leaks**:
   - Inspect `git status` and `git diff` across `k8s/base/`.
   - Confirm `scripts/configure.sh` has not left real secrets or custom domains in:
     - `k8s/base/secret-portal.yaml`
     - `k8s/base/secret-wireguard.yaml`
     - `k8s/base/configmap-users.yaml`
     - `k8s/base/ingress.yaml`
   - Never stage or commit real WireGuard keys, `SESSION_SECRET` values, or private domains.

4. **Check documentation parity**:
   - If environment variables, HTTP routes, ports, RBAC, or K8s resources changed, ensure updates are reflected in:
     - `AGENTS.md` (if any architectural invariant or command changed)
     - `README.md`
     - `docs/deployment.md`
     - `docs/user-and-admin-guide.md`
     - `docs/troubleshooting.md`

5. **Update `HANDOFF.md`**:
   - Refresh **Current Snapshot** with what was changed and which tests/checks were run.
   - Add any new architectural decisions to **Key Architectural Decisions**.
   - List remaining work, blockers, or exact next steps in **Open / Next Tasks** with relevant file paths.

6. **Commit and push**:
   - Stage only intended files, commit with a clear message, and push to the remote branch (`git push`).
   - Confirm `git status` is clean and report the pushed commit SHA to the user.
