# Installation

One Helm chart installs the whole control plane. This page covers the knobs
that matter; the full value list is in [Chart values](../reference/chart-values.md).

## The chart

The chart is published as a versioned, signed OCI artifact on every release:

```bash
helm install kubespaces oci://ghcr.io/kubespaces-io/charts/kubespaces \
  --namespace kubespaces --create-namespace \
  --set operator.enabled=true
```

Pin a specific release with `--version X.Y.Z` (recommended for production).
Verify the chart signature before installing — see
[Verifying what you run](#verifying-what-you-run).

!!! note "From a source checkout"
    To install from a clone (e.g. a development branch), point Helm at the
    local path instead:

    ```bash
    git clone https://github.com/kubespaces-io/kubespaces
    cd kubespaces
    helm install kubespaces charts/kubespaces \
      --namespace kubespaces --create-namespace \
      --set operator.enabled=true
    ```

## What the default install contains

| Component | Default | Production guidance |
|---|---|---|
| API | ✅ | — |
| Web portal | ✅ | — |
| Tenant operator | opt-in (`operator.enabled=true`) | enable it; it is the product |
| PostgreSQL | ✅ built-in StatefulSet, official `postgres` image | point at managed Postgres: `postgresql.enabled=false` + `externalDatabase.*` |
| Keycloak | ✅ built-in, **dev mode**, realm auto-imported | [bring your own Keycloak](#external-keycloak-for-production) — the bundled instance is for evaluation only |

There are **no Bitnami subcharts** — the built-ins are minimal StatefulSets
on official images, designed to be swapped out, not scaled up.

### Portal redirects and existing realms

The bundled Keycloak realm registers only the exact Auth.js callback
`<portal-origin>/api/auth/callback/keycloak` and corresponding web origin.
When `frontend.publicUrl` is set, it is the only registered origin. Otherwise
the chart registers every exposure it renders: the Ingress host (HTTPS when
Ingress TLS is configured) and the `gatewayApi.host` HTTPRoute host (assumed to
be an HTTPS listener on port 443). With neither enabled, it registers the local
evaluation origins `http://localhost:3000` and `http://localhost:8080`. Set
`frontend.publicUrl` to the canonical HTTP(S) origin for a plain-HTTP Gateway
listener, a custom load balancer, a nonstandard port, or a wildcard host.
Use the registered origin in your browser and configure the parent Gateway
with a matching listener and, for HTTPS, a valid certificate. Set
`oidc.issuerUrl` to a Keycloak realm URL reachable from both the browser
and the pods. The CLI's device authorization grant does not require a
portal callback and remains available without the frontend.

For custom ingress or Gateway routing, send `/portal-api/v1` and `/api/auth`
to the frontend and `/api/v1` to the Go API. The browser uses its portal session
on the frontend route; CLI and API integrations keep their direct bearer-token
route. The supplied chart routes already send `/portal-api/v1` to the frontend
through the `/` rule.

An upgrade changes the bootstrap manifest, not an already imported realm.
[Keycloak skips startup import for an existing realm](https://www.keycloak.org/server/importExport).
In the Keycloak admin console, edit the client configured by
`oidc.clientId`. Replace old wildcard **Valid redirect URIs** and implicit
**Web origins** with the exact callback URI(s) and portal origin(s) you use.
Keep the client public, PKCE set to S256, and the device grant enabled if
you use the CLI. Do not delete the realm to apply this change. If
`keycloak.enabled=false`, make the equivalent client changes in your external
Keycloak realm; Helm does not manage it.

## Profiles

The `examples/` directory ships three values profiles:

- `values-kind-demo.yaml` — the [Quickstart](quickstart.md) tier
- `values-gke-test.yaml` — a real cluster with tenant API + app exposure
  enabled (the configuration the E2E suite runs against)
- `values-production.yaml` — external Postgres, external OIDC, real ingress

## External Keycloak for production

The production profile expects an independently operated Keycloak. The
KubeSpaces chart does not install its Operator, create its realm, or migrate
users and sessions from the evaluation instance. These steps document the
Keycloak integration, not compatibility with other OIDC providers.

### Deploy and operate Keycloak separately

Use the upstream [Keycloak Operator installation guide](https://www.keycloak.org/operator/installation)
and [basic deployment guide](https://www.keycloak.org/operator/basic-deployment).
Select a supported version, keep the Operator and its CRDs aligned, and
test upgrades before applying them to production. Provision a supported,
persistent database for Keycloak separately from the KubeSpaces application
database. Neither the Keycloak Operator nor the KubeSpaces chart provisions
that Keycloak database. The team operating Keycloak is responsible for credentials, backups,
restore tests, and upgrades.

Configure a stable HTTPS Keycloak hostname with a trusted certificate. The
production chart requires an absolute HTTPS issuer URL when the API or portal
is enabled; do not include credentials, a query, or a fragment. Upgrade
existing production configurations that still use HTTP by moving every
client to the same trusted HTTPS issuer before upgrading the chart. Confirm
that your ingress or reverse proxy is configured for the chosen TLS termination
mode and restrict administrative routes separately from public login endpoints.
See the upstream [production guidance](https://www.keycloak.org/server/configuration-production).
The browser, CLI, frontend and API must all resolve and trust the same realm
issuer. Discovery must return that exact issuer and reachable endpoints; do not
substitute a cluster-only Service URL for the issuer in the pods.

### Configure the realm and KubeSpaces

1. Create a realm and an OpenID Connect client matching `oidc.clientId`. In
   Keycloak, turn **Client authentication** off (public client), enable
   **Standard flow** (authorization code) for the portal, require S256 PKCE,
   and leave **Direct access grants** off. The frontend uses PKCE and state and
   does not send a client secret. Enable **OAuth 2.0 Device Authorization Grant**
   on the same client if the CLI will be used; it does not need a portal callback.
2. Register the exact **Valid redirect URI**
   `https://kubespaces.example.com/api/auth/callback/keycloak` and **Web origin**
   `https://kubespaces.example.com`, replacing the example origin with the one
   users actually visit. Do not use wildcard callbacks or web origins. Make sure
   the portal hostname and certificate agree with `frontend.publicUrl`, and
   that the proxy routes `/api/auth` and `/portal-api/v1` to the frontend.
   Keep direct `/api/v1` requests routed to the API service for CLI and
   other bearer-token clients. The chart's Ingress and HTTPRoute already use
   this split for builds that include [the portal routing fix](https://github.com/kubespaces-io/kubespaces/pull/153).
3. Create the KubeSpaces realm roles. A new realm does not have them; the
   chart creates them only in the bundled realm. Under **Realm roles**, create
   `kubespaces-admin` and `kubespaces-member` with exactly these names. The
   API matches `kubespaces-admin` literally; `kubespaces-member` keeps the
   realm aligned with the bundled one.
4. Check what Keycloak puts in the **access token**. The API verifies the token
   against the configured issuer and accepts it only when its `aud` contains
   `oidc.clientId` or its `azp` equals that ID. A public client normally uses
   the latter; if using an audience mapper, scope it to this client. The API
   requires a stable, nonempty `sub` claim in the access token. If you
   override Keycloak's default client scopes, retain the built-in `basic`
   scope (or its Subject mapper). The API reads roles only from the access
   token's `realm_access.roles` claim. Make sure the client's scopes include
   a **User Realm Role** mapper with
   **Token Claim Name** `realm_access.roles` and **Add to access token** on
   (Keycloak's default `roles` client scope provides it). Roles placed only in
   the ID token, in `resource_access`, or under another claim name are ignored.
5. Assign `kubespaces-admin` only to an intended bootstrap administrator
   before their first KubeSpaces sign-in. The API reads the role when it first
   creates the user record; existing platform admin status and
   organization/project membership are managed in KubeSpaces, not
   synchronized from later Keycloak role changes. Assign `kubespaces-member`
   to the test member so the CLI smoke test below can show the mapping works:
   `kubespaces whoami` lists the token's realm roles, plus `kubespaces-admin`
   when the account is a platform admin.

Start with `examples/values-production.yaml` and substitute your database,
Secret, and entry point settings. The example's `ingress.className: nginx`
selects an existing IngressClass by name; it does not install a controller.
Replace that value with the class your maintained Ingress controller serves.
Do not install the community `ingress-nginx` controller for a new deployment:
[Kubernetes retired that project](https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/).

If you use Gateway API for the portal instead, set `ingress.enabled: false`
and `gatewayApi.enabled: true`. Set `gatewayApi.host` to your portal hostname
and set `gatewayApi.gateway.name` and `gatewayApi.gateway.namespace` to the
existing Gateway. For production, always set `gatewayApi.gateway.sectionName`
to the name of its HTTPS listener. Leaving it empty lets the route attach to
any compatible listener that admits it, including a plain HTTP listener. The
chart does not create an HTTP-to-HTTPS redirect. Configure TLS on the HTTPS
listener, not in the chart's `ingress.tls` settings. The listener must allow
HTTPRoutes from the Helm release namespace. If the Gateway is in another
namespace, the default `allowedRoutes.namespaces.from: Same` will not attach
the route; use `Selector` with a selector that matches the release namespace.
Use the same portal origin for `frontend.publicUrl` and the Keycloak redirect
URI above.

Add the following settings or confirm that the profile already supplies the
matching values:

```yaml
deploymentMode: production
operator:
  enabled: true
keycloak:
  enabled: false
oidc:
  issuerUrl: https://auth.example.com/realms/kubespaces
  clientId: kubespaces
frontend:
  publicUrl: https://kubespaces.example.com
  existingSecret: kubespaces-portal-auth  # key: auth-secret; shared across replicas
```

Create the referenced frontend Secret before installing. It is the Auth.js
session secret, not a Keycloak client secret. Use the same issuer and client
ID in the CLI; use the API endpoint published by your deployment as
`--server`.

### Smoke test before handing over

Use a non-production environment with a test member and a separate bootstrap
administrator. Before handover, repeat steps 1, 3 and 4 against the production
hostnames with dedicated test accounts, since production can differ in issuer,
client settings, or routing. Run step 5 there only with a disposable tenant.
These checks are a runbook, not evidence that a deployment has passed them.

1. Verify the Keycloak Operator reports the Keycloak resource ready, the
   database is reachable, and issuer discovery succeeds over trusted HTTPS
   from the browser, CLI host, and KubeSpaces pods:
   `https://auth.example.com/realms/kubespaces/.well-known/openid-configuration`.
   Confirm the discovery document's `issuer` matches `oidc.issuerUrl` exactly.
2. Render the chart with your Helm values and verify no bundled Keycloak
   resources appear, the API and frontend use the external issuer and client
   ID, and the callback is routed to the frontend. Install and confirm the API,
   portal, and tenant operator deployments become ready.
3. In a fresh browser session, sign in as the member from the canonical portal
   origin. Confirm that Keycloak returns you to the portal and that the tenant
   list loads. Sign out; repeat as the bootstrap administrator and confirm
   that admin-only actions are available only to the intended account.
4. In an isolated test CLI profile, run:

   ```bash
   export XDG_CONFIG_HOME="$(mktemp -d)"  # run both commands in a test shell
   kubespaces login --server https://kubespaces.example.com \
     --issuer https://auth.example.com/realms/kubespaces --client-id kubespaces
   kubespaces whoami --server https://kubespaces.example.com
   ```

   Pass `--server` to `whoami` as well: `KUBESPACES_CLI_SERVER` overrides the
   saved config, and the temporary `XDG_CONFIG_HOME` does not clear it.
   Finish the device prompt and confirm that `whoami` reports the test user's
   identity and expected KubeSpaces role. A successful device prompt alone
   does not verify that the API accepts the access token. Remove the temporary
   profile after the test; it contains the device-flow credentials.
5. Where tenant provisioning is enabled, create a disposable tenant as an
   authorized test user, confirm the operator marks it ready and kubeconfig
   access works, then delete it and verify cleanup.

### What CI verifies

The [external Keycloak test](https://github.com/kubespaces-io/kubespaces/actions/workflows/external-keycloak-e2e.yml)
installs the chart on kind with `deploymentMode=production` and both bundled
Keycloak and the tenant operator disabled. It does not use
`examples/values-production.yaml` or test that example's nginx Ingress. It
checks a service-account token, a CLI device login, and a member browser sign-in
followed by an authenticated portal API request through the chart's HTTPRoute
on Envoy Gateway, with certificate verification. The test uses private
endpoints and a test CA.
Run the smoke test above for your own hostnames, certificates, and ingress.

## Enabling tenant exposure

Public tenant endpoints require one-time host-cluster preparation (Gateway
API implementation, shared Gateways, DNS, cert-manager) — the full runbook is
[Host cluster preparation](../host-cluster.md). Once prepared:

```yaml
operator:
  enabled: true
  tenantApi:
    domain: example.com
    gateway: {name: kubespaces-api, namespace: kubespaces-system, sectionName: apipassthrough}
  tenantApps:
    domain: example.com
    gateway: {name: kubespaces-apps, namespace: kubespaces-system}
    clusterIssuer: letsencrypt-dns01
```

Leave these empty and KubeSpaces runs in evaluation mode (port-forward
access) — nothing else changes.

## Verifying what you run

Every image is built by GitHub Actions and signed with cosign (keyless,
GitHub OIDC identity). Verify before trusting:

```bash
cosign verify ghcr.io/kubespaces-io/operator:0.2.0 \
  --certificate-identity-regexp \
    '^https://github.com/kubespaces-io/kubespaces/.github/workflows/build.yml@refs/tags/v.*$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The umbrella chart is signed the same way — verify it before installing:

```bash
cosign verify ghcr.io/kubespaces-io/charts/kubespaces:0.8.0 \
  --certificate-identity-regexp \
    '^https://github.com/kubespaces-io/kubespaces/.github/workflows/build.yml@refs/tags/v.*$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

SBOMs (syft) ship with every release artifact. The vCluster chart the
operator installs is **pinned and mirrored** at
`oci://ghcr.io/kubespaces-io/charts/vcluster` — upstream changes can never
break existing installs. Details: [Security](../security.md).

## Upgrading

One version line: a `vX.Y.Z` tag releases the images and the CLI together.
Watch the [changelog](https://github.com/kubespaces-io/kubespaces/blob/main/CHANGELOG.md);
pre-1.0, minor versions may break (see
[RELEASING.md](https://github.com/kubespaces-io/kubespaces/blob/main/RELEASING.md)).

```bash
git pull
kubectl apply -f operator/config/crd/kubespaces.io_tenants.yaml   # CRDs first
helm upgrade kubespaces charts/kubespaces -n kubespaces -f your-values.yaml
```
