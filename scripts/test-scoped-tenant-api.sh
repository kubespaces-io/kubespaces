#!/usr/bin/env bash
# Probe only own disposable tenant through the privately forwarded Envoy proxy.
set -euo pipefail

tenant=${1:?Usage: test-scoped-tenant-api.sh TENANT TENANT_NAMESPACE}
tenant_ns=${2:?Usage: test-scoped-tenant-api.sh TENANT TENANT_NAMESPACE}
mode=${3:-}
[[ -z $mode || $mode == --allow-isolated-tenant ]]
gateway_ns=kubespaces-system
gateway=kubespaces-api
listener=apipassthrough
host="$tenant.api.example.test"
route=tenant-api-"$tenant"
[[ $(kubectl config current-context) == kind-kubespaces-e2e ]] || {
  echo 'Run only in the disposable kind-kubespaces-e2e cluster' >&2
  exit 1
}
umask 077
tmp=$(mktemp -d)
pf_pid=
cleanup() {
  if [[ -n "$pf_pid" ]]; then kill "$pf_pid" 2>/dev/null || true; fi
  rm -rf "$tmp"
}
trap cleanup EXIT

kubectl wait gatewayclass/envoy --for=condition=Accepted --timeout=2m
kubectl wait -n "$gateway_ns" gateway/"$gateway" \
  --for=condition=Accepted --for=condition=Programmed --timeout=4m

for attempt in {1..30}; do
  if kubectl get -n "$gateway_ns" tlsroute "$route" -o json | jq -e \
    --arg gateway "$gateway" --arg ns "$gateway_ns" --arg listener "$listener" --arg host "$host" '
      .metadata.generation as $gen
      | .spec.hostnames == [$host] and any(.status.parents[]?;
          .controllerName == "gateway.envoyproxy.io/gatewayclass-controller"
          and (.parentRef | .name == $gateway and .namespace == $ns and .sectionName == $listener)
          and any(.conditions[]?; .type == "Accepted" and .status == "True" and .observedGeneration == $gen)
          and any(.conditions[]?; .type == "ResolvedRefs" and .status == "True" and .observedGeneration == $gen)
        )' >/dev/null; then
    break
  fi
  if [[ "$attempt" == 30 ]]; then
    kubectl describe -n "$gateway_ns" tlsroute "$route"
    exit 1
  fi
  sleep 2
done

# Select only the Envoy Service for this Gateway, not the tenant Service. This
# keeps the test independent of load balancers and external DNS on kind.
selector="gateway.envoyproxy.io/owning-gateway-namespace=$gateway_ns,gateway.envoyproxy.io/owning-gateway-name=$gateway"
envoy=$(kubectl get services -A -l "$selector" -o json | jq -ce '
  [.items[] | select(.spec.type == "ClusterIP" and any(.spec.ports[]?; .port == 443))]
  | if length == 1 then .[0] else error("expected exactly one private Envoy Service on 443") end
')
envoy_ns=$(jq -er .metadata.namespace <<<"$envoy")
envoy_service=$(jq -er .metadata.name <<<"$envoy")

if [[ "$mode" == --allow-isolated-tenant ]]; then
  # The host owns this additive allow policy. Select only the Envoy Service's
  # pods in its actual namespace and the tenant API Service's target port.
  kubectl get -n "$tenant_ns" networkpolicy kubespaces-tenant-ingress -o name >/dev/null
  kubectl get -n "$tenant_ns" service "$tenant" -o json |
    jq -e --arg ns "$tenant_ns" --arg envoy_ns "$envoy_ns" --argjson envoy "$envoy" '
      def selector:
        .spec.selector | if type == "object" and length > 0 then . else error("missing Service selector") end;
      def target_port:
        [.spec.ports[] | select(.port == 443 and (.protocol // "TCP") == "TCP") | .targetPort]
        | if length == 1 and (.[0] | type == "number" or type == "string") then .[0]
          else error("expected one TCP tenant API target port") end;
      {
        apiVersion: "networking.k8s.io/v1",
        kind: "NetworkPolicy",
        metadata: {name: "e2e-allow-envoy-api", namespace: $ns},
        spec: {
          podSelector: {matchLabels: selector},
          policyTypes: ["Ingress"],
          ingress: [{
            from: [{
              namespaceSelector: {matchLabels: {"kubernetes.io/metadata.name": $envoy_ns}},
              podSelector: {matchLabels: ($envoy | selector)}
            }],
            ports: [{protocol: "TCP", port: target_port}]
          }]
        }
      }' |
    kubectl apply -f -
fi

kubectl port-forward --address 127.0.0.1 -n "$envoy_ns" "svc/$envoy_service" 18443:443 >"$tmp/forward.log" 2>&1 &
pf_pid=$!

# Keep the operator-served kubeconfig's credentials and CA. Replace only the socket
# endpoint, while using the published hostname for SNI and verification.
kubectl get secret "vc-$tenant" -n "$tenant_ns" \
  -o jsonpath='{.data.config}' | base64 -d >"$tmp/tenant.kubeconfig"
server=$(kubectl --kubeconfig "$tmp/tenant.kubeconfig" config view --minify \
  -o jsonpath='{.clusters[0].cluster.server}')
[[ "$server" == "https://$host" || "$server" == "https://$host:443" ]]

for attempt in {1..24}; do
  if kubectl --kubeconfig "$tmp/tenant.kubeconfig" \
      --server https://127.0.0.1:18443 --tls-server-name "$host" \
      --insecure-skip-tls-verify=false --request-timeout=5s \
      get namespace kube-system -o name >"$tmp/result" 2>"$tmp/kubectl.log" &&
      grep -Fxq 'namespace/kube-system' "$tmp/result"; then
    echo "Authenticated vCluster API request succeeded through Envoy TLS passthrough ($host)."
    exit 0
  fi
  kill -0 "$pf_pid" 2>/dev/null || break
  sleep 2
done
cat "$tmp/forward.log" "$tmp/kubectl.log" >&2
exit 1
