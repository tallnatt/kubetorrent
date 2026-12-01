# KubeTorrent Support

Thank you for using **KubeTorrent**. This document explains where to find documentation, how to diagnose common issues, and what information to include when requesting support.

## Documentation

| Guide | What It Covers |
| --- | --- |
| [Deployment & Configuration Guide](docs/deployment.md) | Prerequisites, production & local installation, TLS/NodePort setup, full environment variable reference, storage, RBAC, and network architecture. |
| [User & Administrator Guide](docs/user-and-admin-guide.md) | Signing in with passwords or Passkeys, managing accounts, provisioning/deleting users in `/admin`, HTTP API reference, backups, and upgrades. |
| [Troubleshooting Runbook & FAQ](docs/troubleshooting.md) | Step-by-step fixes for VPN gateway, DNS, Passkeys/sessions, `502 Bad Gateway`, storage/PVC, and permission issues. |

## Getting Help

1. **Check the docs first**: Most setup and runtime problems (WireGuard tunnels, DNS over VPN, Passkey origin mismatches, RWO PVC scheduling, and TLS) are covered in the [Troubleshooting Runbook](docs/troubleshooting.md).
2. **Search existing issues**: Check the repository's [GitHub Issues](https://github.com/tallnatt/kubetorrent/issues) to see if your question or bug has already been reported.
3. **Open a new issue**: If your problem isn't resolved, open a GitHub issue with:
   - **Environment details**: Kubernetes distribution & version (e.g., k3s, kubeadm, kind, EKS), CNI plugin, Ingress controller or external reverse proxy, and node count.
   - **What you expected vs. what happened**: Exact error messages, HTTP status codes, or browser console errors.
   - **Steps to reproduce**: Whether you deployed via `./scripts/configure.sh`, `k8s/overlays/local`, or custom manifests.
   - **Sanitized diagnostics**: Output from the diagnostic commands below.

## Collecting Diagnostics

Run the following commands against your cluster to gather context for a support request:

```bash
# 1. Overview of all resources in the kubetorrent namespace
kubectl get all,pvc,ingress,networkpolicy -n kubetorrent -o wide

# 2. Recent namespace events (sorted chronologically)
kubectl get events -n kubetorrent --sort-by=.metadata.creationTimestamp

# 3. Portal logs
kubectl logs -n kubetorrent deployment/kubetorrent-portal --tail=100

# 4. VPN Gateway logs (both containers + init container)
kubectl logs -n kubetorrent deployment/kubetorrent-vpn-gateway -c gateway-init --tail=50
kubectl logs -n kubetorrent deployment/kubetorrent-vpn-gateway -c wireguard --tail=100
kubectl logs -n kubetorrent deployment/kubetorrent-vpn-gateway -c pod-gateway --tail=100

# 5. Specific user client Pod logs (replace <user> with the affected username)
kubectl describe pod -n kubetorrent -l kubetorrent.io/user=<user>
kubectl logs -n kubetorrent deployment/kubetorrent-client-<user> -c init-qbittorrent-config --tail=50
kubectl logs -n kubetorrent deployment/kubetorrent-client-<user> -c gateway-init --tail=50
kubectl logs -n kubetorrent deployment/kubetorrent-client-<user> -c gateway-sidecar --tail=50
kubectl logs -n kubetorrent deployment/kubetorrent-client-<user> -c qbittorrent --tail=100
```

> **Security Warning — Redact Secrets Before Sharing**
> Never paste the contents of `Secret/wireguard-config` (your WireGuard `PrivateKey`), `Secret/portal-secret` (`SESSION_SECRET`), `Secret/kubetorrent-tls` (TLS private keys), `/data/portal/users.json` (password hashes & credentials), or initial passwords from `ConfigMap/kubetorrent-users` into public issues.

## Reporting Security Issues

If you discover a security vulnerability (such as authentication bypass, session tampering, VPN kill-switch leak, or RBAC privilege escalation), please avoid posting exploit details in a public issue. Use GitHub's private vulnerability reporting on the repository (if enabled) or contact the repository maintainer directly via GitHub so the issue can be addressed responsibly before public disclosure.
