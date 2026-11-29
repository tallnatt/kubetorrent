#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

read -rp "Domain for KubeTorrent (e.g. torrent.example.com): " DOMAIN
read -rp "Email for Let's Encrypt (Certbot): " LE_EMAIL
read -rp "Path to wg-proton.conf [./wg-proton.conf]: " WG_CONF_PATH
WG_CONF_PATH="${WG_CONF_PATH:-./wg-proton.conf}"

if [ ! -f "$WG_CONF_PATH" ]; then
  echo "Error: WireGuard config file not found at $WG_CONF_PATH" >&2
  exit 1
fi

SESSION_SECRET="$(openssl rand -hex 32)"

cat > "${ROOT_DIR}/k8s/base/secret-portal.yaml" <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: portal-secret
  namespace: kubetorrent
type: Opaque
stringData:
  SESSION_SECRET: "${SESSION_SECRET}"
EOF

{
  cat <<'EOF'
apiVersion: v1
kind: Secret
metadata:
  name: wireguard-config
  namespace: kubetorrent
type: Opaque
stringData:
  wg-proton.conf: |
EOF
  sed 's/^/    /' "$WG_CONF_PATH"
} > "${ROOT_DIR}/k8s/base/secret-wireguard.yaml"

sed -i "s|torrent\.example\.com|${DOMAIN}|g" \
  "${ROOT_DIR}/k8s/base/configmap-users.yaml" \
  "${ROOT_DIR}/k8s/base/ingress.yaml"

sed -i "s|admin@example\.com|${LE_EMAIL}|g" \
  "${ROOT_DIR}/k8s/base/configmap-users.yaml"

echo "Checking for a default Kubernetes StorageClass..."
DEFAULT_SC="$(kubectl get storageclass -o jsonpath='{range .items[?(@.metadata.annotations.storageclass\.kubernetes\.io/is-default-class=="true")]}{.metadata.name}{"\n"}{end}' 2>/dev/null | head -n1 || true)"
if [ -z "$DEFAULT_SC" ]; then
  DEFAULT_SC="$(kubectl get storageclass -o jsonpath='{range .items[?(@.metadata.annotations.storageclass\.beta\.kubernetes\.io/is-default-class=="true")]}{.metadata.name}{"\n"}{end}' 2>/dev/null | head -n1 || true)"
fi
if [ -z "$DEFAULT_SC" ]; then
  EXISTING_SCS="$(kubectl get storageclass -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)"
  if [ -n "$EXISTING_SCS" ]; then
    echo "No default StorageClass is set, but the following StorageClasses exist:"
    kubectl get storageclass
    FIRST_SC="$(echo "$EXISTING_SCS" | awk '{print $1}')"
    read -rp "Enter the StorageClass name to mark as default [${FIRST_SC}]: " CHOSEN_SC
    CHOSEN_SC="${CHOSEN_SC:-$FIRST_SC}"
    if ! kubectl get storageclass "$CHOSEN_SC" >/dev/null 2>&1; then
      echo "Error: StorageClass '${CHOSEN_SC}' not found." >&2
      exit 1
    fi
    kubectl patch storageclass "$CHOSEN_SC" -p '{"metadata":{"annotations":{"storageclass.kubernetes.io/is-default-class":"true"}}}'
    DEFAULT_SC="$CHOSEN_SC"
  else
    echo "No StorageClasses found in the cluster. Installing local-path-provisioner and creating default StorageClass 'local-path'..."
    kubectl apply -f https://raw.githubusercontent.com/rancher/local-path-provisioner/v0.0.30/deploy/local-path-storage.yaml
    kubectl rollout status deployment/local-path-provisioner -n local-path-storage --timeout=120s
    kubectl patch storageclass local-path -p '{"metadata":{"annotations":{"storageclass.kubernetes.io/is-default-class":"true"}}}'
    DEFAULT_SC="local-path"
  fi
fi
echo "Using default StorageClass: ${DEFAULT_SC}"

echo "Applying Kustomize manifests from ${ROOT_DIR}/k8s/base..."
kubectl apply -k "${ROOT_DIR}/k8s/base"

echo "Issuing initial Let's Encrypt TLS certificate via Certbot..."
kubectl delete job kubetorrent-certbot-init -n kubetorrent --ignore-not-found >/dev/null 2>&1 || true
kubectl create job --from=cronjob/kubetorrent-certbot-renew kubetorrent-certbot-init -n kubetorrent
kubectl wait --for=condition=complete --timeout=180s job/kubetorrent-certbot-init -n kubetorrent

echo "Done! KubeTorrent is deployed at https://${DOMAIN} with Let's Encrypt TLS."
