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
| Keycloak | ✅ built-in, **dev mode**, realm auto-imported | bring your own OIDC: `keycloak.enabled=false` + `oidc.*` — the bundled instance is for evaluation only |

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

An upgrade changes the bootstrap manifest, not an already imported realm.
[Keycloak skips startup import for an existing realm](https://www.keycloak.org/server/importExport).
In the Keycloak admin console, edit the client configured by
`oidc.clientId`. Replace old wildcard **Valid redirect URIs** and implicit
**Web origins** with the exact callback URI(s) and portal origin(s) you use.
Keep the client public, PKCE set to S256, and the device grant enabled if
you use the CLI. Do not delete the realm to apply this change. If
`keycloak.enabled=false`, make the equivalent client changes in your external
identity provider; Helm does not manage that realm.

## Profiles

The `examples/` directory ships three values profiles:

- `values-kind-demo.yaml` — the [Quickstart](quickstart.md) tier
- `values-gke-test.yaml` — a real cluster with tenant API + app exposure
  enabled (the configuration the E2E suite runs against)
- `values-production.yaml` — external Postgres, external OIDC, real ingress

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
