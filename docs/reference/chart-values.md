# Chart values

The umbrella chart (`charts/kubespaces`) installs the whole control plane.
This page covers the values that change behavior;
[`values.yaml`](https://github.com/kubespaces-io/kubespaces/blob/main/charts/kubespaces/values.yaml)
is the exhaustive, commented source of truth, and `examples/` holds complete
profiles (kind demo, GKE test, production).

## Components

```yaml
api:
  image: {repository: ghcr.io/kubespaces-io/api, tag: "", pullPolicy: IfNotPresent}
  tenantResourceDefaults: {cpu: "", memory: "", storage: "", enforceMaximums: false}

frontend:
  image: {repository: ghcr.io/kubespaces-io/frontend, tag: ""}

operator:
  enabled: false          # flip on — it is the product
  installCRDs: true
  image: {repository: ghcr.io/kubespaces-io/operator, tag: ""}
```

Empty tags follow the chart's appVersion. For dev clusters use
`pullPolicy: Always` or pin digests — mutable tags and node caches disagree.

`api.tenantResourceDefaults` supplies CPU, memory, and storage when a new API
request omits those fields. Each field is opt-in: an empty value leaves the
corresponding quota unset unless the caller requests it. Configured values
must be positive Kubernetes quantities and cover the entire host tenant
namespace, including the vCluster control plane, CoreDNS, and backing
storage, as well as workload headroom. With the default `enforceMaximums: false`,
a caller can request a different positive quota. Set `enforceMaximums: true`
to require all three defaults at API startup and reject requests above any of
them. Omitted values still use the defaults, and callers may request smaller
quotas. Make sure both a default and any smaller quota you request can
accommodate the chosen vCluster profile. This is a per-tenant limit, not a
limit on the combined resources across tenants. Neither setting changes
existing tenants or CRs created directly with Kubernetes.

### Operator RBAC modes

`operator.rbac.mode=legacy` is the current default. It binds the operator to
`cluster-admin`. For a disposable validation cluster, opt in to
`operator.rbac.mode=scoped` with `operator.enabled=true`. That mode grants
explicit resource types and verbs for the pinned OSS vCluster chart
`0.35.2`, plus the permissions needed by the enabled host Gateway features.
It does not grant wildcards, `bind`, `escalate`, or `impersonate`.
Leader election is scoped to the Helm release namespace.

With ordinary Kubernetes RBAC, an identity that lacks `bind` and `escalate`
must already hold the requested permissions at the corresponding scope before
it can create a role or bind it. Keep the operator ServiceAccount free of other
elevated bindings. The pinned chart's rendered roles are not aggregated.
Alternate charts, aggregated ClusterRoles, and host-admin custom values that
require permissions outside the scoped rules are outside this profile.

This is a narrower permission envelope, not namespace isolation for the
operator. It still needs some cluster-wide access to workload objects,
Secrets, namespaces, snapshots, and RBAC objects to provision dynamically named
namespace releases. Production use requires host admission policies that
constrain where the operator and syncers can act, which identities workloads
can use, and what workloads and RBAC labels are allowed. Review any existing
aggregated roles and keep write access to Tenant CRs restricted to trusted host
operators. Do not treat this mode as safe for untrusted host administrators.

To validate an upgrade, keep the same Helm release name and configuration and
change only the RBAC mode. The chart uses a distinct binding name because a
binding's `roleRef` cannot be changed in place. After a successful Helm upgrade,
verify the old `cluster-admin` binding is gone and the ServiceAccount has no
other broad bindings. Test tenant creation, API access via kubeconfig, Helm
reconciliation of an existing tenant, and cleanup. If you use tenant API or
apps exposure, separately verify the TLSRoute, ReferenceGrant, Certificate,
listener, and HTTPRoute. Keep the existing Gateway configuration until its
tenants have been cleaned up.

With Helm 3/4, Python 3 and PyYAML available, run
`python3 scripts/check-operator-rbac.py` from the repository root to verify
both rendered permission profiles against the mirrored chart. CI runs the same
operator-only kind lifecycle for legacy and scoped RBAC, including kubeconfig
access and cleanup. It does not cover a legacy-to-scoped upgrade or the optional
Gateway integrations; validate those on a disposable cluster with the target
admission policies.

## Data & identity

```yaml
deploymentMode: evaluation  # production rejects bundled Keycloak

postgresql:
  enabled: true           # built-in StatefulSet, official postgres image
  persistence: {enabled: true, size: 8Gi, storageClass: ""}
# production: enabled: false + externalDatabase host/port/user/passwordSecret

keycloak:
  enabled: true           # built-in, DEV MODE, realm auto-imported
# production: enabled: false + oidc issuer/clientID of your IdP
```

The bundled Keycloak runs `start-dev` for local evaluation only. It uses
HTTP inside the cluster and stores identity data on the container filesystem;
replacing the pod can lose users, realm changes, and sessions. Do not expose it
publicly, even through a TLS-terminating Ingress or Gateway.

For production, use [the production values example](https://github.com/kubespaces-io/kubespaces/blob/main/examples/values-production.yaml)
or set `deploymentMode: production`, `keycloak.enabled: false`, and an external
issuer and client under `oidc`. Production mode rejects the bundled IdP; it
does not configure, migrate or validate an external IdP. Prepare the external
OIDC client and migrate any existing identities you need before switching.
If you operate Keycloak yourself, follow the upstream
[production configuration guide](https://www.keycloak.org/server/configuration-production)
for persistent storage, TLS, and a production hostname.

## Exposure of the control plane itself

```yaml
ingress:
  enabled: false          # classic Ingress for portal + API

gatewayApi:               # or: ride an existing Gateway as an HTTPRoute
  enabled: false
  host: kubespaces.example.com
  gateway: {name: kubespaces-apps, namespace: kubespaces-system, sectionName: ""}
```

## Tenant namespace isolation

```yaml
operator:
  tenantIsolation:
    podSecurity: ""  # "", audit, or baseline
    ingress: false   # opt in to same-namespace ingress only
```

Both controls are opt-in. Egress is unchanged. See the [isolation guide](../guides/tenant-isolation.md)
for host prerequisites, Gateway policies, rollout and rollback.

## Tenant exposure (networking)

The top-level `networking.*` block is the recommended, DRY home for the shared
domain and the two production Gateways — set the domain once and both the API
and apps paths are wired up ([Production gateway stack](../guides/gateway-stack.md)):

```yaml
networking:
  domain: ""                # <tenant>.api.<domain> and <app>.<tenant>.apps.<domain>
  apiGateway:               # TLS passthrough
    name: ""                # e.g. kubespaces-api
    namespace: ""           # e.g. kubespaces-system
    sectionName: ""         # e.g. apipassthrough
  appsGateway:              # TLS terminate
    name: ""                # e.g. kubespaces-apps
    namespace: ""
  clusterIssuer: ""         # cert-manager ClusterIssuer for per-tenant wildcards
  externalDnsTarget: ""     # optional external-dns override (on-prem IP)
```

The older per-path `operator.tenantApi.*` / `operator.tenantApps.*` keys are
still supported and **take precedence** over `networking.*` when set — the two
spellings are interchangeable and backward compatible. Use the granular keys to
override a single field (e.g. a different domain for apps than for the API):

```yaml
operator:
  # vCluster chart source — defaults to the pinned KubeSpaces OCI mirror
  vclusterChartRef: ""      # e.g. oci://ghcr.io/kubespaces-io/charts/vcluster
  vclusterChartVersion: ""  # e.g. 0.35.2

  tenantApi:                # <tenant>.api.<domain> — TLS passthrough
    domain: ""              # default: networking.domain
    gateway:
      name: ""              # default: networking.apiGateway.name
      namespace: ""         # default: networking.apiGateway.namespace
      sectionName: ""       # default: networking.apiGateway.sectionName
    externalDnsTarget: ""   # default: networking.externalDnsTarget

  tenantApps:               # <app>.<tenant>.apps.<domain> — TLS terminate
    domain: ""              # default: networking.domain
    gateway:
      name: ""              # default: networking.appsGateway.name
      namespace: ""         # default: networking.appsGateway.namespace
    clusterIssuer: ""       # default: networking.clusterIssuer
```

Semantics:

- **Empty = off.** With no `networking`/`tenantApi`/`tenantApps` config the
  operator provisions tenants without any public endpoints (the evaluation
  tier) — identical behavior to pre-exposure releases.
- The API path requires domain + API gateway name + namespace; the apps path
  additionally requires the ClusterIssuer.
- These values become `KUBESPACES_*` environment variables on the operator
  Deployment — useful to know when debugging (`kubectl describe deploy`).
- The Gateways themselves are **not** chart-managed — they are host
  infrastructure, one per cluster: [Host cluster preparation](../host-cluster.md).

## Verifying a render

```bash
helm template kubespaces charts/kubespaces -f your-values.yaml | less
helm lint charts/kubespaces
```
