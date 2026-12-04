"""Render and check the permission envelope against the pinned OSS vCluster chart."""

import argparse
import os
from pathlib import Path
import subprocess
import tempfile

import yaml


ROOT = Path(__file__).resolve().parents[1]
HELM = os.environ.get("HELM", "helm")
CHART = ROOT / "charts/kubespaces"
MIRROR = "oci://ghcr.io/kubespaces-io/charts/vcluster"
VERSION = "0.35.2"
NAMESPACE = "kubespaces-system"
NAME = "kubespaces-operator"
GATEWAY_FLAGS = (
    "networking.domain=demo.invalid,networking.apiGateway.name=shared-api,"
    "networking.apiGateway.namespace=gateways,networking.appsGateway.name=shared-apps,"
    "networking.appsGateway.namespace=gateways,networking.clusterIssuer=test"
)


def run(*args, check=True):
    return subprocess.run(
        [HELM, *map(str, args)], check=check, capture_output=True, text=True, cwd=ROOT
    )


def render(*args):
    return [doc for doc in yaml.safe_load_all(run("template", *args).stdout) if doc]


def rules_as_permissions(role):
    # This profile has only resource rules with explicit groups, resource
    # types, and verbs. Reject other rule forms rather than losing information.
    permissions = set()
    for rule in role["rules"]:
        assert not rule.get("nonResourceURLs"), rule
        assert not rule.get("resourceNames"), rule
        for group in rule["apiGroups"]:
            for resource in rule["resources"]:
                for verb in rule["verbs"]:
                    permissions.add((group, resource, verb))
    return permissions


def verify_profile(archive, use_gateway):
    values = "operator.enabled=true,operator.rbac.mode=scoped"
    render_options = []
    if use_gateway:
        values += "," + GATEWAY_FLAGS
        render_options = [
            "--set",
            "sync.toHost.gatewayApi.enabled=true,"
            "sync.toHost.gatewayApi.httpRoutes.enabled=true,"
            "sync.fromHost.gateways.enabled=true",
            "--set-string",
            "sync.fromHost.gateways.mappings.byName.gateways/shared-apps=default/shared-apps",
            "--api-versions", "gateway.networking.k8s.io/v1/Gateway",
            "--api-versions", "gateway.networking.k8s.io/v1/HTTPRoute",
        ]
    rendered = render(
        "kubespaces", CHART, "-n", NAMESPACE, "--set", values,
        "--show-only", "templates/operator/deployment.yaml",
        "--kube-version", "1.37.0",
    )
    role, = [doc for doc in rendered if doc["kind"] == "ClusterRole"]
    assert role["metadata"]["name"] == f"{NAME}-scoped"
    assert not role.get("aggregationRule")
    ceiling = rules_as_permissions(role)
    risky_verbs = {"*", "bind", "escalate", "impersonate"}
    assert all("*" not in group + resource and verb not in risky_verbs
               for group, resource, verb in ceiling), ceiling
    bindings = [doc for doc in rendered
                if doc["kind"] in {"ClusterRoleBinding", "RoleBinding"}]
    assert len(bindings) == 2, bindings
    assert all(doc["roleRef"]["name"] != "cluster-admin" for doc in bindings)
    for binding in bindings:
        assert binding["subjects"] == [
            {"kind": "ServiceAccount", "name": NAME, "namespace": NAMESPACE}
        ], binding
    cluster_binding, = [doc for doc in bindings if doc["kind"] == "ClusterRoleBinding"]
    assert cluster_binding["roleRef"]["name"] == role["metadata"]["name"]
    leader_role, = [doc for doc in rendered if doc["kind"] == "Role"]
    assert leader_role["metadata"]["namespace"] == NAMESPACE
    leader_binding, = [doc for doc in bindings if doc["kind"] == "RoleBinding"]
    assert leader_binding["metadata"]["namespace"] == NAMESPACE
    assert leader_binding["roleRef"]["name"] == leader_role["metadata"]["name"]
    assert rules_as_permissions(leader_role) == {
        ("coordination.k8s.io", "leases", verb) for verb in {"create", "get", "update"}
    }
    assert not any(resource == "leases" for _, resource, _ in ceiling)

    vcluster = render(
        "tenant", archive, "-n", "kubespaces-tenant-tenant",
        "--kube-version", "1.37.0", *render_options,
    )
    roles = [doc for doc in vcluster if doc["kind"] in {"Role", "ClusterRole"}]
    assert {doc["kind"] for doc in roles} == {"Role", "ClusterRole"}, roles
    assert not any(doc.get("aggregationRule") for doc in roles)
    for doc in roles:
        missing = rules_as_permissions(doc) - ceiling
        assert not missing, f"{doc['kind']}/{doc['metadata']['name']}: {sorted(missing)}"
    known_roles = {(doc["kind"], doc["metadata"]["name"]) for doc in roles}
    for doc in vcluster:
        if doc["kind"] in {"RoleBinding", "ClusterRoleBinding"}:
            ref = doc["roleRef"]
            assert (ref["kind"], ref["name"]) in known_roles, ref

    if use_gateway:
        assert ("gateway.networking.k8s.io", "tlsroutes", "create") in ceiling
        assert ("gateway.networking.k8s.io", "httproutes", "create") in ceiling
        assert ("cert-manager.io", "certificates", "create") in ceiling
    else:
        assert not {group for group, _, _ in ceiling} & {
            "gateway.networking.k8s.io", "cert-manager.io"
        }
    print(f"PASS: {'Tier 2 Gateway' if use_gateway else 'Tier 1'} rules cover mirror {VERSION}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--chart-archive", type=Path,
                        help="Use a previously fetched vCluster 0.35.2 archive")
    args = parser.parse_args()
    provisioner = ROOT / "operator/internal/provisioner/helm.go"
    assert f'DefaultChartVersion = "{VERSION}"' in provisioner.read_text()

    legacy = render("kubespaces", CHART, "-n", NAMESPACE,
                    "--set", "operator.enabled=true",
                    "--show-only", "templates/operator/deployment.yaml")
    legacy_binding, = [doc for doc in legacy if doc["kind"] == "ClusterRoleBinding"]
    assert legacy_binding["metadata"]["name"] == NAME
    assert legacy_binding["roleRef"]["name"] == "cluster-admin"

    # An unreviewed alternate chart must not look like a scoped installation.
    alternate = run("template", "kubespaces", CHART, "--set",
                    "operator.enabled=true,operator.rbac.mode=scoped,"
                    "operator.vclusterChartVersion=0.0.1", check=False)
    assert alternate.returncode and f"only vCluster chart {VERSION}" in alternate.stderr

    with tempfile.TemporaryDirectory() as tmp:
        if args.chart_archive:
            archive = args.chart_archive.resolve()
        else:
            run("pull", MIRROR, "--version", VERSION, "--destination", tmp)
            archive = Path(tmp) / f"vcluster-{VERSION}.tgz"
        verify_profile(archive, use_gateway=False)
        verify_profile(archive, use_gateway=True)


if __name__ == "__main__":
    main()
