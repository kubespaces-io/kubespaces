<p align="center">
  <img src="assets/logo.png" alt="KubeSpaces" width="340">
</p>

<p align="center">
  <strong>The open control plane for virtual Kubernetes tenants.</strong>
</p>

<p align="center">
  <a href="https://github.com/kubespaces-io/kubespaces/releases/latest"><img src="https://img.shields.io/github/v/release/kubespaces-io/kubespaces?sort=semver&color=3730a3&label=release" alt="Release"></a>
  <a href="https://github.com/kubespaces-io/kubespaces/actions/workflows/ci.yml"><img src="https://github.com/kubespaces-io/kubespaces/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/kubespaces-io/kubespaces/actions/workflows/e2e.yml"><img src="https://github.com/kubespaces-io/kubespaces/actions/workflows/e2e.yml/badge.svg" alt="E2E"></a>
  <a href="https://github.com/kubespaces-io/kubespaces/actions/workflows/build.yml"><img src="https://github.com/kubespaces-io/kubespaces/actions/workflows/build.yml/badge.svg" alt="Build &amp; images"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License"></a>
</p>

<p align="center">
  <strong><a href="https://docs.kubespaces.io">Docs</a></strong> · <a href="ROADMAP.md">Roadmap</a> · <a href="https://github.com/orgs/kubespaces-io/projects/3">Project board</a> · <a href="CONTRIBUTING.md">Contributing</a> · <a href="SECURITY.md">Security</a>
</p>

<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a> · <a href="README.it.md">Italiano</a>
</p>

This is the KubeSpaces monorepo: backend API, Tenant operator, web frontend,
and the umbrella Helm chart that deploys a complete installation.
(Predecessor repos — kubespaces-io/login-api, ams0/frontend — are superseded by
this codebase.)

| Component | Where | What |
|-----------|-------|------|
| Backend API | `api/` | Go · chi · pgx · OIDC. Auth, tenant CRUD → Tenant CRs, kubeconfig |
| Operator | `operator/` | Go · controller-runtime. Sole provisioner: Tenant CR → vCluster |
| Frontend | `frontend/` | Next.js 15 · Auth.js (Keycloak). Self-service portal |
| CLI | `cli/` | Go · cobra. `kubespaces` — device-flow login, tenant CRUD, kubeconfigs |
| Chart | `charts/kubespaces/` | The product: one `helm install` for everything |

## Repository layout

```
.
├── api/                       # Backend API — Go (chi, pgx, go-oidc)
│   ├── cmd/api/               #   entrypoint
│   └── internal/              #   auth, server (handlers), store (Postgres + migrations), k8s (Tenant CRs)
├── operator/                  # Tenant operator — Go (controller-runtime, kubebuilder layout)
│   ├── api/v1alpha1/          #   Tenant types (source of truth for the CRD)
│   ├── config/                #   generated CRD + RBAC (make manifests)
│   └── internal/              #   controller (reconciler), provisioner (vCluster via Helm SDK)
├── frontend/                  # Self-service portal — Next.js 15 + Auth.js (Keycloak)
│   └── src/                   #   app router, components, hooks, lib
├── cli/                       # kubespaces CLI — Go (cobra), OIDC device-flow login
│   ├── cmd/kubespaces/        #   entrypoint
│   ├── internal/              #   cli, client, auth, config, kubeconfig
│   └── DESIGN.md              #   command set & design decisions
├── charts/
│   └── kubespaces/            # Umbrella Helm chart — THE product: one install for everything
├── examples/                  # values profiles: kind demo, GKE test, production
├── docs/
│   ├── contracts.md           # inter-component contract (read before touching any component)
│   ├── host-cluster.md        # host prep for tenant exposure (Gateway API, DNS)
│   └── prerequisites.md       # what you need: demo tier vs production tier
├── .github/workflows/         # ci (per-component), build (images → ghcr), release (CLI), chart mirror
├── .goreleaser.yaml           # CLI release: binaries, checksums, Homebrew tap
├── Makefile                   # helm lint / template / install, kind dev loop, CRD apply
├── LICENSE                    # Apache 2.0
└── NOTICE                     # vCluster credit
```

Versioning: one line for the whole repo — a `vX.Y.Z` tag releases the CLI
binaries (goreleaser) and the `api`/`operator`/`frontend` images together.

## Quickstart

```bash
helm install kubespaces oci://ghcr.io/kubespaces-io/charts/kubespaces \
  --namespace kubespaces --create-namespace \
  --set operator.enabled=true
```

The chart is published as a signed OCI artifact on every release; pin a
version with `--version X.Y.Z`. To install from a source checkout instead,
point Helm at `charts/kubespaces`. Verify the chart signature with
[`cosign`](docs/security.md).

This evaluation install includes the Tenant operator and its CRD, the API, the
frontend, PostgreSQL (official `postgres` image), and Keycloak (official image,
dev mode, realm auto-imported). For production, see
`examples/values-production.yaml` for external Postgres, OIDC, and ingress.

The [local quickstart](docs/getting-started/quickstart.md) shows how to create a
tenant and use its kubeconfig. The [kind E2E workflow](.github/workflows/e2e.yml)
tests the operator-only tenant lifecycle; it does not exercise portal login.

## Dev loop

```bash
make lint        # helm lint
make template    # render manifests locally
make kind-up     # local kind cluster
make kind-install # install the demo into the kind cluster
```

## Design notes

- **No Bitnami subcharts.** Broadcom moved Bitnami images behind a subscription
  (2025); a new OSS project should not depend on them. Postgres and Keycloak are
  shipped as minimal built-in StatefulSets on official images for the
  all-in-one profile, and are expected to be replaced by external services in
  production (`postgresql.enabled=false`, `keycloak.enabled=false`).
- **Env-var contract with the API is provisional** until the backend refactor
  lands — names are centralized in `templates/api/deployment.yaml`.
- Operator architecture discussion: [operator/README.md](operator/README.md).
- Planning & decision log: the `plan` repo (sibling directory).

## License

Apache 2.0 — see [LICENSE](LICENSE). Built on [vCluster](https://github.com/loft-sh/vcluster) (Apache 2.0) — see [NOTICE](NOTICE).
