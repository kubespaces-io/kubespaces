#!/usr/bin/env bash
# Run only in the disposable isolation E2E kind cluster, after the operator
# creates its opt-in policy and the CNI becomes ready.
set -euo pipefail

tenant_ns=${1:?Usage: test-tenant-ingress.sh TENANT_NAMESPACE}
outside_ns=kubespaces-isolation-probe
image=docker.io/library/busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec

if [[ $(kubectl config current-context) != kind-kubespaces-e2e ]]; then
  echo 'Run only in the disposable kind-kubespaces-e2e cluster' >&2
  exit 1
fi
kubectl get networkpolicy kubespaces-tenant-ingress -n "$tenant_ns"
kubectl create namespace "$outside_ns"
trap 'kubectl delete namespace "$outside_ns" --wait=false >/dev/null || true' EXIT

for ns in "$tenant_ns" "$outside_ns"; do
  kubectl apply --warnings-as-errors -n "$ns" -f - <<YAML
apiVersion: v1
kind: Pod
metadata:
  name: ingress-check-server
spec:
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65534
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: http
      image: $image
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
      resources:
        requests:
          cpu: 10m
          memory: 8Mi
        limits:
          cpu: 100m
          memory: 32Mi
      command:
        - sh
        - -ec
        - mkdir -p /tmp/www; echo '$ns' > /tmp/www/index.html; exec httpd -f -p 8080 -h /tmp/www
      readinessProbe:
        httpGet:
          path: /
          port: 8080
---
apiVersion: v1
kind: Pod
metadata:
  name: ingress-check-client
spec:
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65534
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: client
      image: $image
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: ["ALL"]
      resources:
        requests:
          cpu: 10m
          memory: 8Mi
        limits:
          cpu: 100m
          memory: 32Mi
      command: [sleep, "900"]
YAML
  kubectl wait -n "$ns" --for=condition=Ready \
    pod/ingress-check-server pod/ingress-check-client --timeout=120s
done

pod_url() {
  local ip
  ip=$(kubectl get pod ingress-check-server -n "$1" -o jsonpath='{.status.podIP}')
  [[ -n "$ip" ]] || return 1
  printf 'http://%s:8080/' "$ip"
}

fetch() {
  kubectl exec -n "$1" ingress-check-client -- wget -q -T 3 -O - "$2"
}

tenant_url=$(pod_url "$tenant_ns")
outside_url=$(pod_url "$outside_ns")
# Positive controls verify both clients, routes, and servers. Use pod IPs to
# avoid counting a DNS failure as an ingress deny.
[[ $(fetch "$tenant_ns" "$tenant_url") == "$tenant_ns" ]]
[[ $(fetch "$outside_ns" "$outside_url") == "$outside_ns" ]]

# Require an explicit timeout from inside the client. A failed kubectl exec,
# HTTP error, or refused port does not count as a policy deny.
result=$(kubectl exec -n "$outside_ns" ingress-check-client -- sh -ec '
  if output=$(wget -T 3 -O - "$1" 2>&1); then
    echo "Unexpected cross-namespace response: $output" >&2
    exit 1
  fi
  case "$output" in
    *"timed out"*) echo ingress-timeout ;;
    *) echo "$output" >&2; exit 1 ;;
  esac
' probe "$tenant_url")
[[ "$result" == ingress-timeout ]]
[[ $(fetch "$tenant_ns" "$tenant_url") == "$tenant_ns" ]]
echo 'Opt-in tenant ingress: same-namespace traffic allowed; other-namespace ingress denied.'
