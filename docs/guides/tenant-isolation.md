# Tenant namespace isolation (opt-in)

The operator can apply two independent safeguards to **host namespaces it owns**.
Both are off by default. They do not change the pinned vCluster release.

```yaml
operator:
  enabled: true
  tenantIsolation:
    podSecurity: audit
    ingress: false
```

## Pod Security Admission

The host API server must run [Pod Security Admission](https://kubernetes.io/docs/concepts/security/pod-security-admission/).

- **Empty:** no operator-applied Pod Security labels.
- **`audit`:** report violations of `restricted` through admission warnings and
  audit annotations, but do not add an enforcement label.
- **`baseline`:** enforce `baseline` on new Pods, while continuing to warn
  and audit against `restricted`.

Start with audit for an existing installation. Audit annotations require the
host audit pipeline to retain them. Enforcement applies to new and replaced
Pods, not Pods already running. Inspect host-side vCluster, synced workload and
storage-related admission warnings before rolling it out. Labels use the host's
default policy version unless specified separately by the host administrator.

**Do not turn on restricted enforcement for the bundled chart without testing
a constrained control-plane configuration.** The pinned 0.35.2 chart renders
a root syncer and an init container without a compatible restricted context.
The operator deliberately does not offer a restricted-enforcement setting yet.

The operator does not replace conflicting Pod Security labels placed by a host
administrator. Align administrator-managed labels with the chosen profile or
keep Pod Security managed outside KubeSpaces. Namespaces not owned by the
Tenant are not enrolled automatically.

## Namespace ingress

With `operator.tenantIsolation.ingress: true`, the operator creates
`kubespaces-tenant-ingress` in each owned host namespace before installing the
vCluster release. It selects all pods and allows pod ingress from **that host
namespace only**. Existing independently authorized traffic stays allowed
because [Kubernetes NetworkPolicies are additive](https://kubernetes.io/docs/concepts/services-networking/network-policies/).
The host CNI must enforce NetworkPolicy; creating the object alone does not
filter traffic. Node traffic and host-network workloads are subject to the
host/CNI's platform rules. This does not isolate workloads from each other
when they share the same host namespace.

- **Local evaluation:** confirm that tenant API access via the documented
  [port-forward path](../getting-started/quickstart.md) works through the host's
  CNI and kubelet. Do not rely on port-forward as a test of Gateway traffic.
- **Gateways:** before enabling ingress isolation in a cluster with exposed
  tenants, install additional host-managed NetworkPolicies allowing only the
  actual API/apps Gateway data-plane **pods** to the relevant tenant ports.
  Match both the source namespace and workload labels in the same peer. The
  data-plane pod namespace may differ from the Gateway object's namespace.
  Check the tenant API, HTTPS app backends and their health checks separately.
  If a controller or load balancer sends traffic from outside the cluster,
  confirm how the CNI reports sources before creating an allow rule.
- **Egress:** this profile does not restrict it. It makes no claim to block
  access to other tenants, metadata services or host services through egress.
  Before adding a host-managed egress policy, identify the control-plane
  syncer's path to the host Kubernetes API (including Service NAT/endpoint
  CIDRs), DNS including any NodeLocal DNSCache, storage/plugin flows, and
  required workload egress. Permit only those flows through the appropriate
  selectors or CIDRs for the host/CNI. Test installation, workload DNS and
  storage, vCluster sync, normal tenant egress, and deletion before deploying
  a default-deny egress policy. Node image pulls are separate from pod egress.

## Migration and rollback

These settings apply when the running operator reconciles existing owned
namespaces as well as new ones. Validate in a non-production host with the same
CNI, DNS, storage and Gateway topology before enabling for existing tenants.
Keep host-admin exceptions in separate NetworkPolicies. Preserve the operator's
ownership annotations on tenant namespaces.

To roll back, set `podSecurity: ""` and `ingress: false`, then leave the operator
running until reconciliation finishes. It removes its own ingress policy and
only Pod Security labels it previously set and still owns. Separate host
policies and administrator-managed labels remain in place. If the operator
cannot be used for rollback, inspect and remove only its own policy, labels
and annotations using the host administration workflow.
