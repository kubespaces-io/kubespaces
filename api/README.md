# KubeSpaces API

Backend HTTP API for KubeSpaces. Authenticates users via OIDC (Keycloak),
persists tenant metadata and an audit log in Postgres, and creates/deletes
`Tenant` custom resources (`kubespaces.io/v1alpha1`, cluster-scoped). It never
provisions vClusters itself — the operator does; tenant status is read live
from the CR.

See [OpenAPI 3.0](openapi.yaml) for routes and payloads, and
[the component contract](../docs/contracts.md) for cross-component behavior.

## Run locally

Requires a kubeconfig pointing at a cluster with the Tenant CRD installed,
plus reachable Postgres and Keycloak (port-forward both from the cluster):

```sh
kubectl port-forward svc/postgres 5432:5432 &
kubectl port-forward svc/keycloak 8081:8080 &

export KUBESPACES_DB_HOST=localhost
export KUBESPACES_DB_PORT=5432
export KUBESPACES_DB_NAME=kubespaces
export KUBESPACES_DB_USER=kubespaces
export KUBESPACES_DB_PASSWORD=changeme
export KUBESPACES_OIDC_ISSUER_URL=http://localhost:8081/realms/kubespaces
export KUBESPACES_OIDC_CLIENT_ID=kubespaces

go run ./cmd/api
```

Migrations are embedded and run automatically at startup. Kubernetes access
uses in-cluster config when deployed, falling back to `~/.kube/config` locally.

## Environment variables

| Var | Required | Default | Meaning |
|-----|----------|---------|---------|
| KUBESPACES_DB_HOST | yes | – | Postgres host |
| KUBESPACES_DB_PORT | no | 5432 | Postgres port |
| KUBESPACES_DB_NAME | yes | – | Database name |
| KUBESPACES_DB_USER | yes | – | Database user |
| KUBESPACES_DB_PASSWORD | yes | – | Database password |
| KUBESPACES_OIDC_ISSUER_URL | yes | – | OIDC issuer URL (discovery) |
| KUBESPACES_OIDC_CLIENT_ID | yes | – | Expected audience/azp (`kubespaces`) |
| KUBESPACES_LISTEN_ADDR | no | :8080 | HTTP listen address |

## API rate limits

Authenticated requests are limited by verified OIDC subject, per API replica.
The token buckets refill continuously and start with the listed burst capacity.
Tenant creation, tenant deletion, and invitations each have a separate budget
in addition to the general mutation budget. Organization and project invitation
creation share one invitation budget. `/healthz` is not limited.

| Environment variable | Default | Scope |
|----------|---------|---------|
| `KUBESPACES_API_READS_PER_MINUTE` | 300 | Authenticated reads, including polling |
| `KUBESPACES_API_MUTATIONS_PER_MINUTE` | 60 | All authenticated mutations |
| `KUBESPACES_API_TENANT_CREATES_PER_MINUTE` | 3 | Tenant creation |
| `KUBESPACES_API_TENANT_DELETES_PER_MINUTE` | 3 | Tenant deletion |
| `KUBESPACES_API_INVITATIONS_PER_HOUR` | 20 | Invitations |

Set a budget to `0` to disable just that budget. An over-limit request receives
HTTP 429 and a `Retry-After` header in seconds. Limits are per process; use an
external policy for quotas that must apply across replicas. Each replica
tracks at most 8,192 active subjects, expires idle entries, and uses a shared
limited overflow budget while the table is full.

The Helm chart sets these from `api.rateLimits` (`readsPerMinute`,
`mutationsPerMinute`, `tenantCreatesPerMinute`, `tenantDeletesPerMinute`,
`invitationsPerHour`). A key set to `null` is not rendered, so the API default
above applies; `0` is rendered as `"0"` and disables that budget. If
`api.extraEnv` already sets one of these variables, that entry takes precedence
and the chart renders only it, so existing overrides keep working on upgrade.

## Test

```sh
go test ./...
```

The store integration tests (including concurrent admin revocation) are
skipped unless `KUBESPACES_TEST_DB_DSN` points at a throwaway PostgreSQL
database. To run them explicitly:

```sh
KUBESPACES_TEST_DB_DSN='postgres://postgres:postgres@localhost:5432/kubespaces_test?sslmode=disable' \
  go test ./internal/store -run Integration -count=1
```

## Build image

```sh
docker build -t ghcr.io/kubespaces-io/api .
```
