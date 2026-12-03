# ADR: Provision tenants through per-host agents

Status: **Proposed**. No feature or API change ships with this ADR.

Tracks [issue #39](https://github.com/kubespaces-io/kubespaces/issues/39).
This is a proposal for placement across a fleet, not for moving an existing
tenant between hosts or making the management control plane highly available.

## Context and decision

Today the portal, CLI, and GitOps all converge on the cluster-scoped
`Tenant` CR. PostgreSQL holds user and organization metadata and audit
history, not provisioning state. The operator owns the tenant namespace,
quota, vCluster Helm release, routes, status, and finalizer. The API reads
the kubeconfig Secret referenced by the Tenant. Keep those boundaries from
the [component contracts](../contracts.md) and
[architecture](../concepts/architecture.md). The [roadmap](https://github.com/kubespaces-io/kubespaces/blob/main/ROADMAP.md)
already lists an agent model as exploratory.

**Use a central scheduler with an outbound, per-host agent.** The scheduler
chooses a host, but the existing provisioning logic runs on that host using
a host-local ServiceAccount. The API does not acquire remote Kubernetes
credentials or provision workloads. The central `Tenant` remains the
authoritative intent and status; any local projection used to reuse the
reconciler is not independently editable through the fleet API.

| Criterion | Central operator with remote Kubernetes clients | Central placement + per-host agent |
| --- | --- | --- |
| First implementation | Simpler: reuse Helm/controller clients; no new work protocol. | Adds agent install, enrollment, compatibility, and a work/results protocol. |
| Networking | Management plane needs reachability to every host's kube-apiserver. | Hosts initiate outbound TLS to one broker; private kube-apis need not be reachable from management. |
| Credentials | Management stores and rotates credentials capable of provisioning on every enrolled host. | Host privileges stay under each host's RBAC. Management holds enrollment and protocol authority, not remote kubeconfigs. |
| Outage behavior | One remote timeout or connection pool can slow shared reconciliation unless isolated. | Hosts reconcile assigned work locally; one partition stalls its own new actions and status, not other hosts. |
| Security cost | Smaller protocol surface but a larger credential concentration. | New authentication and trust boundary. A compromised management plane can still request allowed work across hosts; agents must enforce local policy. |

Keep a pluggable provisioner; fleet support must not require a change to the
pinned, mirrored vCluster chart or a paid vCluster capability.

## Ownership and placement

- **Enrollment inventory:** Introduce an admin-managed, cluster-scoped
  `HostCluster`. Its immutable identity is the object UID, not its friendly
  name. Desired state includes allowed organization/project policies, trusted
  placement labels (region, provider, hardware class, compliance tier),
  allocatable scheduling budget, endpoint configuration, and drain/disable
  state. Observed state holds server-received heartbeat time, agent protocol
  and capability versions, host conditions, and advisory capacity. Do not
  treat agent-reported compliance labels or capacity as administrator approval.
- **Tenant intent and status:** Add an optional placement request to
  `Tenant.spec` and an opaque assigned host reference, assignment epoch, and
  placement/host reachability conditions to `Tenant.status`. Extend existing
  status fields and lifecycle phases rather than changing their meaning.
  Preserve generation checks and reject stale results.
- **Scheduling:** Check project policy and quota, then filter for health,
  current credentials, supported capabilities, eligible labels, requested
  resources, and whether the host accepts new work. Honor an explicit host
  before a label selector or default policy; requested placement never
  overrides authorization. The default may use only enabled eligible hosts,
  with a deterministic tie-break. An explicit host that cannot satisfy the
  request leaves the Tenant pending with a reason; do not silently fall back.
- **Reservations and recovery:** Persist a per-host reservation keyed by
  Tenant UID and assignment epoch before publishing work. Use an optimistic
  concurrency update of a bounded per-host allocation record to prevent two
  schedulers from consuming the final slot. The reservation and Tenant status
  are separate writes: make publication idempotent, replay the same
  reservation after a crash, and reconcile incomplete reservations. Reclaim
  capacity only when there was no dispatch or the enrolled host confirms
  cleanup. Never treat a heartbeat timeout as proof a tenant was not created.
- **Sticky assignments:** Once work is published, placement stays put until
  confirmed teardown. Draining stops new placements and lets operators
  observe existing tenants; it does not evict, move, or duplicate them. A
  disconnected host marks status stale and keeps deletion pending behind the
  finalizer. Do not auto-reassign during a partition. Any abandoned-host
  recovery requires a future, explicit administrative procedure.

## Enrollment and reconciliation protocol

1. A fleet administrator creates a `HostCluster` and issues a short-lived,
   single-use enrollment credential bound to that host UID. A host admin
   installs the agent and provides the management broker endpoint and its
   trusted CA. The host generates a private key locally and proves
   possession at enrollment. The broker binds its short-lived client identity
   to the one enrolled host; no Kubernetes admin kubeconfig is uploaded.
2. Run renewal, revocation and host re-enrollment as explicit operations.
   Persist the host key in a restricted host-local Secret; separate the
   broker's client-auth trust from end-user OIDC. Recheck host enrollment on
   each assignment and status exchange, including existing sessions after
   revocation. A recreated HostCluster with the same name must not inherit
   previous authorization.
3. Start with a versioned HTTPS pull/ack protocol with mutually authenticated,
   bounded long polls, per-host backoff, and a broker-visible work cursor.
   The broker authorizes only assignments belonging to that host. Key
   idempotency by Tenant UID, assignment epoch, and desired generation.
   The agent updates a local projection and reuses the provisioning
   reconciler, including cleanup. It publishes only bounded condition and
   endpoint snapshots, tied to the same identity and generation. Do not send
   raw CRs containing unrelated tenant metadata, URLs for arbitrary callbacks,
   shell instructions, the central database, or user tokens to agents.
4. Keep host networking and provisioning privileges local and least-privilege
   across the bootstrap/agent and provisioner identities. Apply the same quota,
   namespace ownership checks, admission, network policies, chart pinning and
   values override policy as the single-host controller. Refuse to adopt
   a pre-existing namespace or release belonging to a different tenant UID.

## Tenant networking, credentials, and operability

- Publish the endpoint observed on the assigned host only after its agent
  verifies it is ready. Scope shared Gateway listeners, certificates, and
  DNS to the assigned host and its approved zones. Tenant API SNI passthrough,
  apps hostname isolation, and per-tenant permissions still follow the
  [networking contract](../concepts/networking.md). Keep single-host DNS names
  unchanged. Do not enable external placement for a project until its hosts
  have a tenant API endpoint reachable from authorized clients. Host-local
  port-forward remains a development fallback requiring that host's own
  Kubernetes context; the management plane will not proxy remote kube-apis.
- Keep the tenant kubeconfig Secret on its assigned host. The API first
  authorizes the user and looks up the current assignment; for remote tenants,
  a bounded broker request relays the requested kubeconfig from that exact
  agent over its authenticated session. Do not persist kubeconfigs in the
  central DB, CR status, assignment queue or logs. Reject results with stale
  assignment epochs or mismatched server hostnames. A stale/offline agent
  returns a clear not-ready result, not a localhost or other host's
  kubeconfig. Review credential lifetime and whether shorter-lived tenant-only
  credentials are feasible before exposing the fleet API.
- Management reports pending placement, host availability, provisioning
  and deletion separately. Use bounded metrics for queue depth and age, host
  heartbeat freshness, assignment attempts, reconciliation lag and failures.
  Audit enrollment/rotation/revocation, assignment, administrative policy
  changes, and kubeconfig delivery outcomes without credentials. Keep tenant
  IDs out of metric labels; use IDs for scoped audit correlation, not for
  exposing other projects' inventory or policy to ordinary tenants.

## Delivery and acceptance gates

| Phase | Deliverable and gate |
| --- | --- |
| 0. Preserve local behavior | With fleet off by default, existing installs need no new CR, external service, or credentials. Existing Tenants, namespace names, finalizers, API/CLI, and kubeconfig flow work through a clean install and N-1 chart upgrade. The implicit local host is host #1; no old Tenant is re-created or moved. |
| 1. Inventory and enrollment | Deliver `HostCluster`, admin enrollment, broker, identity rotation and status only. In CI enroll two independent test hosts using outbound-only paths. Exercise expired/reused credentials, revocation and reconnect, and attempts by one test identity to read another host's work. Confirm management holds no remote Kubernetes credentials. |
| 2. Scheduling and local reconciliation | Land placement policy and reservation tests before enabling remote actions. Exercise explicit host/selector, default-to-local, ineligible project, unhealthy and draining hosts, last-slot concurrency, crash after reservation, duplicate work, and stale status/epoch rejection. Two-host E2E confirms each Tenant exists only on its recorded host. |
| 3. Credentials, networking, and public surfaces | Exercise portal/CLI/GitOps parity, correct kubeconfig endpoint and CA validation for both hosts, other-tenant credentials denied, no public exposure without correct host policy, and local docs and charts remaining compatible. Test management restart, one host partition/rejoin, and deletion completion after confirmed host cleanup. Validate that routing and credential material do not cross assignments. |
| 4. Operational readiness | Publish enrollment, credential rotation and host-offboarding runbooks, plus a bounded load test. Enrollment and rollout remain opt-in until the isolation and failure-mode checks above pass. |

An operator losing connectivity cannot promise cleanup or capacity on that
host. Keep cross-host migration, automated failover of running tenants,
control-plane HA and production scale guarantees out of this epic.
