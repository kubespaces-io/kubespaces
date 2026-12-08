#!/usr/bin/env bash
# Production-profile API fixture, optionally exercising a CLI device login.
# Use a fresh disposable kind cluster; never point this at a shared cluster.
set -euo pipefail

export KUBECONFIG=${1:?Provide an isolated kubeconfig for the disposable cluster}
mode=${2:-}
portal=${3:-}
[[ -z $mode || $mode == --cli-device ]]
[[ -z $portal || ( $mode == --cli-device && $portal == --portal ) ]]
[[ $# -le 3 ]]
[[ $(kubectl config current-context) == kind-external-oidc-e2e ]]
for namespace in external-identity kubespaces; do
  existing=$(kubectl get namespace "$namespace" --ignore-not-found -o name)
  [[ -z "$existing" ]] || { echo "Expected a clean cluster, found $existing" >&2; exit 1; }
done
cd "$(dirname "${BASH_SOURCE[0]}")/.."

umask 077
scratch=$(mktemp -d)
pids=()
cleanup() {
  local pid
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; done
  rm -rf -- "$scratch"
}
trap cleanup EXIT

host=keycloak.external-identity.svc.cluster.local
issuer="https://$host:8443/realms/smoke"
client=kubespaces-smoke
device_client=kubespaces-device-smoke
portal_client=kubespaces-portal-smoke
portal_host=portal.kubespaces.test
portal_url="https://$portal_host:18443"
device_member=kind-device-member
device_email=kind-device-member@example.invalid
device_subject=d47ce100-0001-0001-0001-000000000001
api_image=ghcr.io/kubespaces-io/api:external-oidc-e2e
openssl rand -hex 24 | tr -d '\n' > "$scratch/database-password"
openssl rand -hex 24 | tr -d '\n' > "$scratch/client-secret"
if [[ "$mode" == --cli-device ]]; then
  openssl rand -hex 24 | tr -d '\n' > "$scratch/member-password"
  getent ahostsv4 "$host" | awk '$1 == "127.0.0.1" { ok=1 } END { exit !ok }'
fi
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj '/CN=KubeSpaces kind test CA' \
  -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
  -keyout "$scratch/ca.key" -out "$scratch/ca.crt" 2>/dev/null
openssl req -new -newkey rsa:2048 -nodes -subj "/CN=$host" \
  -keyout "$scratch/tls.key" -out "$scratch/server.csr" 2>/dev/null
printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\nbasicConstraints=critical,CA:FALSE\n' "$host" > "$scratch/server.ext"
openssl x509 -req -in "$scratch/server.csr" -CA "$scratch/ca.crt" -CAkey "$scratch/ca.key" \
  -CAcreateserial -days 2 -extfile "$scratch/server.ext" -out "$scratch/tls.crt" 2>/dev/null

# Extend only the CI image with the public lab CA. Do not copy private keys or
# credentials into the build context, and don't disable TLS verification.
mkdir "$scratch/image"
cp "$scratch/ca.crt" "$scratch/image/"
docker build -t kubespaces-api-oidc-base api
docker build -t "$api_image" -f - "$scratch/image" <<'DOCKER'
FROM kubespaces-api-oidc-base
# Add the lab root to the existing, readable Linux CA directory. Go
# loads the public system bundle and appends this test-only trust anchor.
COPY --chmod=0644 ca.crt /etc/ssl/certs/kubespaces-kind-oidc.pem
ENV SSL_CERT_DIR=/etc/ssl/certs
DOCKER
kind load docker-image "$api_image" --name external-oidc-e2e

kubectl create namespace external-identity
kubectl create namespace kubespaces
for ns in external-identity kubespaces; do
  kubectl -n "$ns" create secret generic external-db --from-file=password="$scratch/database-password"
done
kubectl -n external-identity create secret tls keycloak-tls --cert="$scratch/tls.crt" --key="$scratch/tls.key"
jq -n --arg client "$client" --rawfile secret "$scratch/client-secret" '{
  realm:"smoke", enabled:true, sslRequired:"all",
  roles:{realm:[{name:"kubespaces-member"}]},
  defaultRoles:["kubespaces-member"],
  clients:[{
    clientId:$client, enabled:true, protocol:"openid-connect",
    publicClient:false, secret:$secret, clientAuthenticatorType:"client-secret",
    serviceAccountsEnabled:true, standardFlowEnabled:false, directAccessGrantsEnabled:false,
    defaultClientScopes:["roles"]
  }]
}' > "$scratch/smoke-realm.json"
if [[ "$mode" == --cli-device ]]; then
  jq --arg client "$device_client" --arg member "$device_member" --arg email "$device_email" \
    --arg subject "$device_subject" \
    --rawfile password "$scratch/member-password" '
      .clients += [{
        clientId:$client, enabled:true, protocol:"openid-connect",
        publicClient:true, standardFlowEnabled:false,
        directAccessGrantsEnabled:false,
        # Keep the built-in Subject mapper when overriding the default scopes.
        defaultClientScopes:["basic","profile","email","roles"],
        attributes:{"oauth2.device.authorization.grant.enabled":"true"}
      }]
      | .users = [{
        id:$subject, username:$member, enabled:true, email:$email, emailVerified:true,
        firstName:"Kind", lastName:"Member", realmRoles:["kubespaces-member"],
        credentials:[{type:"password",value:$password,temporary:false}]
      }]
    ' "$scratch/smoke-realm.json" > "$scratch/realm-with-member.json"
  mv "$scratch/realm-with-member.json" "$scratch/smoke-realm.json"
fi
if [[ "$portal" == --portal ]]; then
  jq --arg client "$portal_client" --arg url "$portal_url" '
    .clients += [{
      clientId:$client, enabled:true, protocol:"openid-connect",
      publicClient:true, standardFlowEnabled:true, directAccessGrantsEnabled:false,
      defaultClientScopes:["basic","profile","email","roles"],
      redirectUris:[$url+"/api/auth/callback/keycloak"], webOrigins:[$url],
      attributes:{"pkce.code.challenge.method":"S256"}
    }]
  ' "$scratch/smoke-realm.json" > "$scratch/realm-with-portal.json"
  mv "$scratch/realm-with-portal.json" "$scratch/smoke-realm.json"
fi
kubectl -n external-identity create secret generic keycloak-realm --from-file="$scratch/smoke-realm.json"

kubectl -n external-identity apply -f - <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: postgres
spec:
  selector:
    matchLabels: {app: postgres}
  template:
    metadata:
      labels: {app: postgres}
    spec:
      containers:
        - name: postgres
          image: postgres:18.7
          env:
            - {name: POSTGRES_DB, value: keycloak}
            - {name: POSTGRES_USER, value: smoke}
            - name: POSTGRES_PASSWORD
              valueFrom:
                secretKeyRef: {name: external-db, key: password}
          readinessProbe:
            exec:
              command: [pg_isready, -h, "127.0.0.1", -U, smoke, -d, keycloak]
---
apiVersion: v1
kind: Service
metadata:
  name: postgres
spec:
  selector: {app: postgres}
  ports:
    - {port: 5432, targetPort: 5432}
YAML
kubectl -n external-identity rollout status deployment/postgres --timeout=4m
# A separate database for the API, on the same disposable Postgres server.
kubectl -n external-identity exec deploy/postgres -- psql -U smoke -d keycloak -v ON_ERROR_STOP=1 \
  -c 'CREATE DATABASE kubespaces'

kubectl -n external-identity apply -f - <<YAML
apiVersion: apps/v1
kind: Deployment
metadata:
  name: keycloak
spec:
  selector:
    matchLabels: {app: keycloak}
  template:
    metadata:
      labels: {app: keycloak}
    spec:
      containers:
        - name: keycloak
          image: quay.io/keycloak/keycloak:26.8.2
          args:
            - start
            - --import-realm
            - --hostname=https://$host:8443
            - --https-certificate-file=/fixture/tls/tls.crt
            - --https-certificate-key-file=/fixture/tls/tls.key
          env:
            - {name: KC_DB, value: postgres}
            - {name: KC_DB_URL, value: "jdbc:postgresql://postgres:5432/keycloak"}
            - {name: KC_DB_USERNAME, value: smoke}
            - name: KC_DB_PASSWORD
              valueFrom:
                secretKeyRef: {name: external-db, key: password}
          readinessProbe:
            tcpSocket: {port: 8443}
            periodSeconds: 5
          volumeMounts:
            - {name: tls, mountPath: /fixture/tls, readOnly: true}
            - {name: realm, mountPath: /opt/keycloak/data/import, readOnly: true}
      volumes:
        - name: tls
          secret: {secretName: keycloak-tls}
        - name: realm
          secret: {secretName: keycloak-realm}
---
apiVersion: v1
kind: Service
metadata:
  name: keycloak
spec:
  selector: {app: keycloak}
  ports:
    - {port: 8443, targetPort: 8443}
YAML
kubectl -n external-identity rollout status deployment/keycloak --timeout=5m
kubectl -n external-identity port-forward --address 127.0.0.1 svc/keycloak 8443:8443 > "$scratch/idp.log" 2>&1 &
pids+=("$!")
oidc=(curl --fail --silent --show-error --noproxy "$host" --cacert "$scratch/ca.crt" --resolve "$host:8443:127.0.0.1")
"${oidc[@]}" --retry 20 --retry-connrefused --retry-delay 1 "$issuer/.well-known/openid-configuration" |
  jq -e --arg issuer "$issuer" '.issuer == $issuer and (.jwks_uri | startswith($issuer + "/"))' >/dev/null

helm install kubespaces charts/kubespaces -n kubespaces \
  --set deploymentMode=production --set keycloak.enabled=false --set postgresql.enabled=false \
  --set frontend.enabled=false --set operator.enabled=false \
  --set-string "oidc.issuerUrl=$issuer" --set-string "oidc.clientId=$client" \
  --set externalDatabase.host=postgres.external-identity.svc.cluster.local \
  --set externalDatabase.username=smoke --set externalDatabase.database=kubespaces \
  --set externalDatabase.existingSecret=external-db \
  --set "api.image.tag=${api_image##*:}" --set api.image.pullPolicy=Never
if ! kubectl -n kubespaces rollout status deployment/kubespaces-api --timeout=6m; then
  # The Pod may have restarted while retrying discovery. Include current and
  # previous startup logs, but strip the fixture's generated secret format.
  for log_source in current previous; do
    flags=()
    if [[ "$log_source" == previous ]]; then flags+=(--previous); fi
    echo "KubeSpaces API startup diagnostics $log_source:" >&2
    kubectl -n kubespaces logs deployment/kubespaces-api "${flags[@]}" --tail=80 2>/dev/null |
      sed -E 's/[[:xdigit:]]{48}/[fixture secret redacted]/g' >&2 || true
  done
  exit 1
fi
statefulsets=$(kubectl -n kubespaces get statefulsets -o name)
test -z "$statefulsets"
kubectl -n kubespaces port-forward --address 127.0.0.1 svc/kubespaces-api 18080:8080 > "$scratch/api.log" 2>&1 &
pids+=("$!")

# Request an ordinary service-account token, and keep it out of stdout and the
# curl command line. The API separately resolves discovery and JWKS over TLS.
"${oidc[@]}" "$issuer/protocol/openid-connect/token" \
  --data grant_type=client_credentials --data-urlencode "client_id=$client" \
  --data-urlencode "client_secret@$scratch/client-secret" |
  jq -er '.access_token | select(type == "string" and length > 0) | "Authorization: Bearer " + .' > "$scratch/authorization"
# Decode only to compare expected claims; the API does signature verification.
subject=$(python3 - "$scratch/authorization" "$issuer" "$client" <<'PYCODE'
import base64
import json
from pathlib import Path
import sys

payload = Path(sys.argv[1]).read_text().split()[2].split(".")[1]
claims = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))
if claims.get("iss") != sys.argv[2] or claims.get("azp") != sys.argv[3] or not claims.get("sub"):
    sys.exit("Unexpected fixture token claims")
print(claims["sub"])
PYCODE
)
curl --fail --silent --show-error --noproxy 127.0.0.1 --retry 12 --retry-connrefused --retry-delay 1 \
  --header "@$scratch/authorization" http://127.0.0.1:18080/api/v1/me |
  jq -e --arg subject "$subject" '.subject == $subject and (.roles | index("kubespaces-admin") == null)' >/dev/null
echo 'Production-profile API accepted a service-account token from external Keycloak over verified HTTPS.'


if [[ "$mode" == --cli-device ]]; then
  # The API and CLI must use the same public client for normal user login.
  helm upgrade kubespaces charts/kubespaces -n kubespaces --reuse-values \
    --set-string "oidc.clientId=$device_client" --wait --timeout 6m
  kubectl -n kubespaces rollout status deployment/kubespaces-api --timeout=6m
  kubectl -n kubespaces port-forward --address 127.0.0.1 deployment/kubespaces-api 18081:8080 > "$scratch/cli-api.log" 2>&1 &
  pids+=("$!")
  curl --fail --silent --show-error --noproxy 127.0.0.1 --retry 12 --retry-connrefused --retry-delay 1 \
    http://127.0.0.1:18081/healthz >/dev/null
  go -C cli build -trimpath -o "$scratch/kubespaces" ./cmd/kubespaces
  mkdir -p "$scratch/browser-home/.pki/nssdb" "$scratch/bin"
  # A real, isolated Chromium trust store; do not disable certificate checks.
  nss="sql:$scratch/browser-home/.pki/nssdb"
  certutil -N --empty-password -d "$nss"
  certutil -A -d "$nss" -n "Kubespaces kind lab root" -t "C,," -i "$scratch/ca.crt"
  # Keep the CLI from attempting to open a desktop browser on the CI runner.
  printf '#!/usr/bin/env bash\nexit 0\n' > "$scratch/bin/xdg-open"
  chmod 700 "$scratch/bin/xdg-open"
  cp scripts/external-oidc-e2e/device.cjs "$scratch/device.cjs"
  npm install --prefix "$scratch" --ignore-scripts --no-audit --no-fund --save-exact playwright-core@1.65.2
  HOME="$scratch/browser-home" XDG_CONFIG_HOME="$scratch/cli-config" XDG_DATA_HOME="$scratch/browser-home/.local/share" \
    PATH="$scratch/bin:$PATH" SSL_CERT_FILE="$scratch/ca.crt" NO_PROXY="$host,127.0.0.1" no_proxy="$host,127.0.0.1" \
    node "$scratch/device.cjs" "$scratch" "$issuer" "$device_client" "$device_member" "$device_email" "$device_subject"
fi


if [[ "$portal" == --portal ]]; then
  getent ahostsv4 "$portal_host" | awk '$1 == "127.0.0.1" { ok=1 } END { exit !ok }'
  openssl req -new -newkey rsa:2048 -nodes -subj "/CN=$portal_host" \
    -keyout "$scratch/portal.key" -out "$scratch/portal.csr" 2>/dev/null
  printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\nbasicConstraints=critical,CA:FALSE\n' \
    "$portal_host" > "$scratch/portal.ext"
  openssl x509 -req -in "$scratch/portal.csr" -CA "$scratch/ca.crt" -CAkey "$scratch/ca.key" \
    -CAserial "$scratch/ca.srl" -days 2 -extfile "$scratch/portal.ext" -out "$scratch/portal.crt" 2>/dev/null
  kubectl -n kubespaces create secret tls portal-smoke-tls --cert="$scratch/portal.crt" --key="$scratch/portal.key"
  kubectl apply -f scripts/fixtures/portal-gateway.yaml
  kubectl wait gatewayclass/envoy --for=condition=Accepted --timeout=2m

  frontend_image=ghcr.io/kubespaces-io/frontend:external-oidc-e2e
  docker build -t kubespaces-frontend-oidc-base frontend
  docker build -t "$frontend_image" -f - "$scratch/image" <<'DOCKER'
FROM kubespaces-frontend-oidc-base
COPY --chmod=0644 ca.crt /etc/ssl/certs/kubespaces-kind-oidc.pem
ENV NODE_EXTRA_CA_CERTS=/etc/ssl/certs/kubespaces-kind-oidc.pem
DOCKER
  kind load docker-image "$frontend_image" --name external-oidc-e2e
  helm upgrade kubespaces charts/kubespaces -n kubespaces --reuse-values \
    --set-string "oidc.clientId=$portal_client" --set frontend.enabled=true \
    --set-string "frontend.publicUrl=$portal_url" \
    --set gatewayApi.enabled=true --set-string "gatewayApi.host=$portal_host" \
    --set gatewayApi.gateway.name=portal-smoke --set gatewayApi.gateway.namespace=kubespaces \
    --set gatewayApi.gateway.sectionName=https \
    --set "frontend.image.tag=${frontend_image##*:}" --set frontend.image.pullPolicy=Never \
    --wait --timeout 6m
  for component in api frontend; do
    kubectl -n kubespaces rollout status "deployment/kubespaces-$component" --timeout=6m
  done
  kubectl -n kubespaces exec deployment/kubespaces-frontend -- node -e '
    const issuer = process.env.AUTH_KEYCLOAK_ISSUER;
    fetch(issuer + "/.well-known/openid-configuration", { signal: AbortSignal.timeout(10000) })
      .then(async (r) => {
        if (!r.ok || (await r.json()).issuer !== issuer) throw new Error("issuer mismatch");
        console.log("The portal pod reached external Keycloak over verified HTTPS.");
      })
      .catch(() => { console.error("The portal pod could not verify OIDC discovery."); process.exitCode = 1; });
  '
  kubectl -n kubespaces wait gateway/portal-smoke --for=condition=Programmed --timeout=3m
  route_ready=false
  for attempt in {1..30}; do
    if kubectl -n kubespaces get httproute kubespaces -o json | jq -e '
      any(.status.parents[]?;
        .parentRef.name == "portal-smoke" and .parentRef.sectionName == "https"
        and any(.conditions[]?; .type == "Accepted" and .status == "True")
        and any(.conditions[]?; .type == "ResolvedRefs" and .status == "True"))
    ' >/dev/null; then
      route_ready=true
      break
    fi
    sleep 2
  done
  [[ "$route_ready" == true ]] || { echo "Portal HTTPRoute was not accepted and resolved." >&2; exit 1; }
  selector="gateway.envoyproxy.io/owning-gateway-namespace=kubespaces,gateway.envoyproxy.io/owning-gateway-name=portal-smoke"
  envoy=$(kubectl get services -A -l "$selector" -o json | jq -ce '
    [.items[] | select(any(.spec.ports[]?; .port == 443))]
    | if length == 1 then .[0] else error("Expected one Envoy HTTPS Service") end')
  envoy_ns=$(jq -er .metadata.namespace <<<"$envoy")
  envoy_name=$(jq -er .metadata.name <<<"$envoy")
  kubectl -n "$envoy_ns" port-forward --address 127.0.0.1 "svc/$envoy_name" 18443:443 > "$scratch/portal.log" 2>&1 &
  pids+=("$!")
  curl --fail --silent --show-error --noproxy "$portal_host" --cacert "$scratch/ca.crt" \
    --max-time 8 --retry 20 --retry-all-errors --retry-delay 1 "$portal_url/" >/dev/null
  echo "The Helm HTTPRoute served the portal through Envoy over verified HTTPS."
  cp scripts/external-oidc-e2e/portal.cjs "$scratch/portal.cjs"
  HOME="$scratch/browser-home" XDG_DATA_HOME="$scratch/browser-home/.local/share" \
    NO_PROXY="$host,$portal_host,127.0.0.1" no_proxy="$host,$portal_host,127.0.0.1" \
    node "$scratch/portal.cjs" "$scratch" "$portal_url" "$issuer" "$portal_client" "$device_member" "$device_email" "$device_subject"
fi
