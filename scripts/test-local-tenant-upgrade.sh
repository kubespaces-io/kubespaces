#!/usr/bin/env bash
# Run only against the dedicated disposable kind cluster, never the active context.
set -euo pipefail

baseline_chart=${1:?usage: test-local-tenant-upgrade.sh BASELINE_CHART [legacy|scoped]}
rbac_mode=${2:-legacy}
rbac_flags=()
case "$rbac_mode" in
  legacy) ;; # Keep exercising the candidate chart's default.
  scoped) rbac_flags+=(--set-string operator.rbac.mode=scoped) ;;
  *) echo "Expected legacy or scoped RBAC mode" >&2; exit 2 ;;
esac
context=kind-kubespaces-upgrade
system_ns=kubespaces-system
tenant=upgrade-e2e
tenant_ns=kubespaces-tenant-$tenant
marker=upgrade-marker
port=
work=$(mktemp -d)
pf_pid=

host() { kubectl --context "$context" "$@"; }

stop_forwarding() {
  if [[ -n "$pf_pid" ]]; then
    kill "$pf_pid" 2>/dev/null || true
    wait "$pf_pid" 2>/dev/null || true
    pf_pid=
  fi
  port=
}

cleanup() {
  local rc=$?
  set +e
  stop_forwarding
  if (( rc != 0 )); then
    # Resource summaries only: never print the served kubeconfig or Secret data.
    host -n "$system_ns" get deployments,pods
    host -n "$tenant_ns" get statefulsets,pods,services
    host get tenant "$tenant"
  fi
  rm -rf "$work"
}
trap cleanup EXIT

# This must be a fresh install, not a pre-existing release.
host get namespace kube-system >/dev/null
common=(--kube-context "$context" --namespace "$system_ns" --wait --timeout 5m
  --set operator.enabled=true --set api.enabled=false --set frontend.enabled=false
  --set keycloak.enabled=false --set postgresql.enabled=false)
baseline_tag='0.9.4@sha256:397bc9c1fe45c17ced00a785d9a7e746f2dfb4c6d6d9eba90556bf67ebccca30'
helm install kubespaces "$baseline_chart" --create-namespace "${common[@]}" \
  --set-string "operator.image.tag=$baseline_tag" --set operator.image.pullPolicy=IfNotPresent

assert_binding_role() {
  local binding=$1 expected=$2 role
  role=$(host get clusterrolebinding "$binding" -o jsonpath='{.roleRef.name}')
  if [[ "$role" != "$expected" ]]; then
    echo "$binding does not reference the expected ClusterRole ($expected)" >&2
    return 1
  fi
}

# Confirm the starting state really is legacy before opting in to scoped RBAC.
if [[ "$rbac_mode" == scoped ]]; then
  assert_binding_role kubespaces-operator cluster-admin
fi

host apply -f - <<EOF_TENANT
apiVersion: kubespaces.io/v1alpha1
kind: Tenant
metadata:
  name: $tenant
spec:
  displayName: Upgrade acceptance tenant
  owner: ci@kubespaces.io
EOF_TENANT

ready() { host wait "tenant/$tenant" --for=jsonpath='{.status.phase}'=Ready --timeout=10m; }
tenant_uid() { host get tenant "$tenant" -o jsonpath='{.metadata.uid}'; }
namespace_uid() { host get namespace "$tenant_ns" -o jsonpath='{.metadata.uid}'; }
secret_ref() {
  host get "tenant/$tenant" -o jsonpath='{.status.kubeconfigSecretRef.name}/{.status.kubeconfigSecretRef.key}'
}

guest() {
  # Only the ephemeral loopback-forwarded endpoint gets this TLS override.
  kubectl --kubeconfig "$work/tenant.kubeconfig" --server "https://127.0.0.1:$port" \
    --insecure-skip-tls-verify --request-timeout=5s "$@"
}

connect_guest() {
  local stage=$1 secret_name secret_key attempt pf_rc
  IFS=/ read -r secret_name secret_key <<< "$(secret_ref)"
  test -n "$secret_name"
  test -n "$secret_key"
  umask 077
  host -n "$tenant_ns" get secret "$secret_name" \
    -o "go-template={{index .data \"$secret_key\"}}" | base64 -d > "$work/tenant.kubeconfig"
  test -s "$work/tenant.kubeconfig"
  # Start kubectl directly: a background host() call makes $! the wrapper
  # shell PID, and killing that shell can leave kubectl listening.
  # Let kubectl choose a free local port for each connection.
  kubectl --context "$context" -n "$tenant_ns" port-forward --address 127.0.0.1 \
    "svc/$tenant" :443 >"$work/port-forward.log" 2>&1 &
  pf_pid=$!
  for ((attempt=0; attempt<30; attempt++)); do
    if ! kill -0 "$pf_pid" 2>/dev/null; then
      pf_rc=0
      wait "$pf_pid" || pf_rc=$?
      pf_pid=
      echo "$stage: kubectl port-forward exited early (status $pf_rc)" >&2
      return 1
    fi
    if [[ -z "$port" ]]; then
      port=$(sed -nE 's/^Forwarding from 127\.0\.0\.1:([1-9][0-9]*) -> [0-9]+$/\1/p' "$work/port-forward.log")
    fi
    if [[ -n "$port" ]] && guest get namespace kube-system -o name >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  if [[ -z "$port" ]]; then
    echo "$stage: kubectl port-forward did not report a loopback listener" >&2
  else
    echo "$stage: Tenant API did not answer using the served kubeconfig" >&2
  fi
  return 1
}

assert_same() {
  local field=$1 before=$2 after=$3
  if [[ -z "$before" || "$before" != "$after" ]]; then
    echo "$field changed during the upgrade (or was missing)" >&2
    return 1
  fi
}

ready
before_tenant=$(tenant_uid)
before_namespace=$(namespace_uid)
before_secret=$(secret_ref)
test -n "$before_tenant"
test -n "$before_namespace"
connect_guest "Before upgrade"
guest -n default create configmap "$marker" --from-literal="tenantUID=$before_tenant"
marker_uid() { guest -n default get configmap "$marker" -o jsonpath='{.metadata.uid}'; }
before_marker=$(marker_uid)
test -n "$before_marker"
stop_forwarding

helm upgrade kubespaces charts/kubespaces --reset-values "${common[@]}" \
  --set-string operator.image.tag=e2e-upgrade --set operator.image.pullPolicy=Never "${rbac_flags[@]}"
host -n "$system_ns" rollout status deployment/kubespaces-operator --timeout=5m
test "$(host -n "$system_ns" get deployment kubespaces-operator -o jsonpath='{.spec.template.spec.containers[?(@.name=="operator")].image}')" = ghcr.io/kubespaces-io/operator:e2e-upgrade

if [[ "$rbac_mode" == scoped ]]; then
  assert_binding_role kubespaces-operator-scoped kubespaces-operator-scoped
  subject=$(host get clusterrolebinding kubespaces-operator-scoped \
    -o jsonpath='{.subjects[0].kind}/{.subjects[0].namespace}/{.subjects[0].name}')
  test "$subject" = "ServiceAccount/$system_ns/kubespaces-operator"
  legacy=$(host get clusterrolebinding kubespaces-operator --ignore-not-found -o name)
  if [[ -n "$legacy" ]]; then
    echo "The legacy operator binding still exists after the scoped upgrade" >&2
    exit 1
  fi
fi

# Force a harmless new generation so a Ready status left over from before
# the upgrade cannot stand in for a reconcile by the candidate operator.
host patch "tenant/$tenant" --type=merge -p '{"spec":{"displayName":"Upgraded acceptance tenant"}}'
generation=$(host get "tenant/$tenant" -o jsonpath='{.metadata.generation}')
test -n "$generation"
host wait "tenant/$tenant" --for="jsonpath={.status.observedGeneration}=$generation" --timeout=5m
ready
assert_same "Tenant UID" "$before_tenant" "$(tenant_uid)"
assert_same "Tenant namespace UID" "$before_namespace" "$(namespace_uid)"
assert_same "Kubeconfig Secret reference" "$before_secret" "$(secret_ref)"
connect_guest "After upgrade"
assert_same "Guest marker UID" "$before_marker" "$(marker_uid)"
assert_same "Guest marker data" "$before_tenant" "$(guest -n default get configmap "$marker" -o jsonpath='{.data.tenantUID}')"

stop_forwarding

host delete tenant "$tenant" --wait=true --timeout=5m
host wait --for=delete "namespace/$tenant_ns" --timeout=5m
echo "The v0.9.4 tenant retained its identity, workload data and API access after upgrade, and cleaned up on deletion."
