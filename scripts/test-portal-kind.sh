#!/usr/bin/env bash
# Full all-in-one evaluation smoke test. Run on a private Linux host/runner with
# Docker Engine, a fresh kind cluster, and Chrome/Chromium. Never aim at a shared cluster.
set -euo pipefail

[[ ${1:-} == portal-e2e-* ]] || { echo "Usage: bash $0 portal-e2e-<unique> /path/to/cluster.kubeconfig"; exit 2; }
cluster=$1
export KUBECONFIG=${2:?Use an isolated kubeconfig for the disposable cluster}
[[ $(kubectl config current-context) == "kind-$cluster" ]]
existing_namespace=$(kubectl get namespace kubespaces --ignore-not-found -o name)
[[ -z $existing_namespace ]]
cd "$(dirname "${BASH_SOURCE[0]}")/.."
umask 077
export SMOKE_DIR
SMOKE_DIR=$(mktemp -d)
pids=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; done
  rm -rf -- "$SMOKE_DIR"
}
trap cleanup EXIT
export CHROME_BIN=${CHROME_BIN:-$(command -v google-chrome || command -v chromium)}
# Use the documented canonical URL consistently for browsing and callbacks.
export PORTAL_URL=http://localhost:8080
# Bind Keycloak only to the private Docker bridge, not the LAN. That same IP
# reaches both the browser and the API/frontend pods, keeping issuer URLs exact.
bridge=$(docker network inspect kind --format '{{range .IPAM.Config}}{{println .Gateway}}{{end}}' | awk '/^[0-9]+\./ {print; exit}')
[[ -n "$bridge" ]]
export KEYCLOAK_URL="http://$bridge:8081"
export SMOKE_PASSWORD
SMOKE_PASSWORD=$(openssl rand -hex 24)

image_flags=()
for component in operator api frontend; do
  image="ghcr.io/kubespaces-io/$component:$cluster"
  docker build -t "$image" "$component"
  kind load docker-image "$image" --name "$cluster"
  image_flags+=(--set-string "$component.image.tag=$cluster" --set "$component.image.pullPolicy=Never")
done

# Exercise opt-in quota enforcement on the real portal path. These test
# quantities leave room for the pinned vCluster control plane and backing PVC.
export SMOKE_QUOTA_CPU=4 SMOKE_QUOTA_MEMORY=8Gi SMOKE_QUOTA_STORAGE=20Gi
helm install kubespaces charts/kubespaces --namespace kubespaces --create-namespace \
  -f examples/values-kind.yaml "${image_flags[@]}" \
  --set-string "oidc.issuerUrl=$KEYCLOAK_URL/auth/realms/kubespaces" \
  --set-string "frontend.publicUrl=$PORTAL_URL" \
  --set api.tenantResourceDefaults.enforceMaximums=true \
  --set-string "api.tenantResourceDefaults.cpu=$SMOKE_QUOTA_CPU" \
  --set-string "api.tenantResourceDefaults.memory=$SMOKE_QUOTA_MEMORY" \
  --set-string "api.tenantResourceDefaults.storage=$SMOKE_QUOTA_STORAGE"
for component in postgres keycloak; do
  kubectl -n kubespaces rollout status "statefulset/kubespaces-$component" --timeout=6m
done
kubectl -n kubespaces port-forward --address "$bridge" svc/kubespaces-keycloak 8081:8080 >"$SMOKE_DIR/keycloak.log" 2>&1 &
pids+=("$!")
for component in api frontend operator; do
  kubectl -n kubespaces rollout status "deployment/kubespaces-$component" --timeout=6m
done
kubectl -n kubespaces port-forward --address localhost svc/kubespaces-frontend 8080:80 >"$SMOKE_DIR/portal.log" 2>&1 &
pids+=("$!")
curl --retry 20 --retry-connrefused --retry-delay 1 -fsS "$KEYCLOAK_URL/auth/realms/kubespaces/.well-known/openid-configuration" |
  jq -e --arg issuer "$KEYCLOAK_URL/auth/realms/kubespaces" '.issuer == $issuer' >/dev/null
# Verify discovery from the actual portal pod as well as from the browser host.
kubectl -n kubespaces exec deployment/kubespaces-frontend -- node -e '
  const issuer = process.env.AUTH_KEYCLOAK_ISSUER;
  fetch(issuer + "/.well-known/openid-configuration", { signal: AbortSignal.timeout(10000) })
    .then(async (r) => {
      if (!r.ok || (await r.json()).issuer !== issuer) throw new Error("issuer mismatch");
      console.log("The portal pod reached the configured OIDC issuer.");
    })
    .catch(() => { console.error("The portal pod could not verify OIDC discovery."); process.exitCode = 1; });
'
curl --retry 20 --retry-connrefused --retry-delay 1 -fsS "$PORTAL_URL/" >/dev/null
printf '{"username":"portal-smoke","enabled":true,"email":"portal-smoke@example.invalid","emailVerified":true,"firstName":"Portal","lastName":"Smoke","credentials":[{"type":"password","value":"%s","temporary":false}]}\n' "$SMOKE_PASSWORD" |
  kubectl -n kubespaces exec -i statefulset/kubespaces-keycloak -- sh -ec '
    set -eu
    kcadm=/opt/keycloak/bin/kcadm.sh
    config_dir=$(mktemp -d)
    config="$config_dir/kcadm.config"
    trap '\''rm -rf -- "$config_dir"'\'' EXIT
    "$kcadm" config credentials --config "$config" --server http://127.0.0.1:8080/auth \
      --realm master --user "$KC_BOOTSTRAP_ADMIN_USERNAME" --password "$KC_BOOTSTRAP_ADMIN_PASSWORD"
    cat > "$config_dir/user.json"
    "$kcadm" create users --config "$config" -r kubespaces -f "$config_dir/user.json"
  '
cp scripts/portal-e2e/smoke.cjs "$SMOKE_DIR/smoke.cjs"
npm install --prefix "$SMOKE_DIR" --ignore-scripts --no-audit --no-fund --save-exact playwright-core@1.65.2
node "$SMOKE_DIR/smoke.cjs"
