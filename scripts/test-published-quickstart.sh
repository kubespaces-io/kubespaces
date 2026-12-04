#!/usr/bin/env bash
# Run only in a freshly created, disposable kind cluster named kubespaces.
set -euo pipefail

[[ $(kubectl config current-context) == kind-kubespaces ]]
assert_absent() {
  local existing
  # Only a successful lookup with no result means the cluster is clean.
  if ! existing=$(kubectl get "$@" --ignore-not-found -o name); then
    echo "Could not check for existing resource: $*" >&2
    return 1
  fi
  if [[ -n $existing ]]; then
    echo "Expected a clean kind cluster, but found: $existing" >&2
    return 1
  fi
}
assert_absent namespace kubespaces
assert_absent crd tenants.kubespaces.io
assert_absent namespace kubespaces-tenant-demo

umask 077
scratch=$(mktemp -d)
pf_pid=
cleanup() {
  if [[ -n $pf_pid ]]; then kill "$pf_pid" 2>/dev/null || true; fi
  rm -f -- "$scratch/guest.kubeconfig" "$scratch/port-forward.log"
  rmdir -- "$scratch"
}
trap cleanup EXIT

# Keep these steps identical to the public kubespaces.io quickstart. No source
# checkout chart, registry login, locally built images or values overrides.
helm install kubespaces oci://ghcr.io/kubespaces-io/charts/kubespaces \
  --version 0.9.4 \
  --namespace kubespaces --create-namespace \
  --set operator.enabled=true

kubectl apply -f - <<'YAML'
apiVersion: kubespaces.io/v1alpha1
kind: Tenant
metadata:
  name: demo
spec:
  owner: you@example.com
YAML

for workload in deployment/kubespaces-{api,frontend,operator} statefulset/kubespaces-{keycloak,postgres}; do
  kubectl rollout status -n kubespaces "$workload" --timeout=5m
done
kubectl wait tenant/demo --for=jsonpath='{.status.phase}'=Ready --timeout=10m

kubectl get secret vc-demo -n kubespaces-tenant-demo \
  -o jsonpath='{.data.config}' | base64 -d > "$scratch/guest.kubeconfig"
test -s "$scratch/guest.kubeconfig"
kubectl port-forward -n kubespaces-tenant-demo --address 127.0.0.1 svc/demo 8443:443 \
  > "$scratch/port-forward.log" 2>&1 &
pf_pid=$!

# The evaluation API is reached only via this loopback port-forward.
guest=(kubectl --kubeconfig "$scratch/guest.kubeconfig" --server https://127.0.0.1:8443
       --insecure-skip-tls-verify --request-timeout=5s)
ready=
for ((attempt=0; attempt<30; attempt++)); do
  if [[ $("${guest[@]}" get namespace kube-system -o name 2>/dev/null) == namespace/kube-system ]]; then
    ready=1
    break
  fi
  if ! kill -0 "$pf_pid" 2>/dev/null; then break; fi
  sleep 2
done
if [[ -z $ready ]]; then
  cat "$scratch/port-forward.log" >&2
  echo 'The released tenant kubeconfig did not reach its API through the local port-forward.' >&2
  exit 1
fi

"${guest[@]}" -n default create configmap published-quickstart --from-literal=source=oci-chart
test "$("${guest[@]}" -n default get configmap published-quickstart -o jsonpath='{.data.source}')" = oci-chart
kubectl delete tenant demo --wait=true --timeout=5m
kubectl wait --for=delete namespace/kubespaces-tenant-demo --timeout=5m
echo 'Published v0.9.4 quickstart passed: install, tenant API read/write, and tenant deletion.'
