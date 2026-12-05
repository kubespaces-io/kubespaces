#!/usr/bin/env python3
"""Verify the bundled Keycloak client using only Helm and Python stdlib."""

import json
from pathlib import Path
import subprocess
import unittest


REPO = Path(__file__).resolve().parents[1]
CHART = REPO / "charts/kubespaces"
CALLBACK_PATH = "/api/auth/callback/keycloak"


def render(*values, template="templates/keycloak/realm-configmap.yaml"):
    command = ["helm", "template", "demo", str(CHART)]
    if template:
        command += ["--show-only", template]
    for value in values:
        command += ["--set-string", value] if value.startswith("frontend.publicUrl=") else ["--set", value]
    return subprocess.run(command, text=True, capture_output=True, check=False)


class RealmTest(unittest.TestCase):
    def assert_client(self, origins, *values):
        rendered = render(*values)
        self.assertEqual(rendered.returncode, 0, rendered.stderr)
        realm = json.loads(rendered.stdout.split("kubespaces-realm.json: |", 1)[1])
        client = realm["clients"][0]
        self.assertEqual(client["redirectUris"], [origin + CALLBACK_PATH for origin in origins])
        self.assertEqual(client["webOrigins"], origins)
        self.assertEqual(client["standardFlowEnabled"], bool(origins))
        self.assertTrue(client["publicClient"])
        self.assertFalse(client["directAccessGrantsEnabled"])
        self.assertEqual(client["attributes"]["pkce.code.challenge.method"], "S256")
        self.assertEqual(client["attributes"]["oauth2.device.authorization.grant.enabled"], "true")

    def test_evaluation_origins(self):
        self.assert_client(["http://localhost:3000", "http://localhost:8080"])

    def test_ingress_origins(self):
        self.assert_client(["http://portal.example.test"], "ingress.enabled=true", "ingress.host=portal.example.test")
        self.assert_client(
            ["https://portal.example.test"],
            "ingress.enabled=true", "ingress.host=portal.example.test", "ingress.tls[0].secretName=portal-tls",
        )

    def test_gateway_origin(self):
        values = ("gatewayApi.enabled=true", "gatewayApi.host=portal.example.test")
        self.assert_client(["https://portal.example.test"], *values)

        frontend = render(*values, template="templates/frontend/deployment.yaml")
        self.assertEqual(frontend.returncode, 0, frontend.stderr)
        self.assertRegex(frontend.stdout, r'- name: AUTH_URL\s+value: "https://portal\.example\.test"')

        route = render(*values, template="templates/httproute.yaml")
        self.assertEqual(route.returncode, 0, route.stderr)
        self.assertIn('hostnames:\n    - "portal.example.test"', route.stdout)
        self.assertRegex(route.stdout, r"value: /api/auth\s+backendRefs:\s+- name: demo-kubespaces-frontend")
        self.assertRegex(route.stdout, r"value: /api\s+backendRefs:\s+- name: demo-kubespaces-api")

    def test_ingress_routes_auth_callbacks_to_the_frontend(self):
        ingress = render("ingress.enabled=true", template="templates/ingress.yaml")
        self.assertEqual(ingress.returncode, 0, ingress.stderr)
        self.assertRegex(
            ingress.stdout,
            r"path: /api/auth\s+pathType: Prefix\s+backend:\s+service:\s+name: demo-kubespaces-frontend",
        )
        self.assertRegex(
            ingress.stdout,
            r"path: /api\s+pathType: Prefix\s+backend:\s+service:\s+name: demo-kubespaces-api",
        )

    def test_ingress_and_gateway_origins(self):
        self.assert_client(
            ["https://portal.example.test", "https://gw.example.test"],
            "ingress.enabled=true", "ingress.host=portal.example.test", "ingress.tls[0].secretName=portal-tls",
            "gatewayApi.enabled=true", "gatewayApi.host=gw.example.test",
        )
        self.assert_client(
            ["https://portal.example.test"],
            "ingress.enabled=true", "ingress.host=portal.example.test", "ingress.tls[0].secretName=portal-tls",
            "gatewayApi.enabled=true", "gatewayApi.host=portal.example.test",
        )

    def test_explicit_origin_overrides_gateway(self):
        values = (
            "gatewayApi.enabled=true", "gatewayApi.host=portal.example.test",
            "gatewayApi.gateway.sectionName=http", "frontend.publicUrl=http://portal.example.test:8443",
        )
        self.assert_client(["http://portal.example.test:8443"], *values)
        frontend = render(*values, template="templates/frontend/deployment.yaml")
        self.assertEqual(frontend.returncode, 0, frontend.stderr)
        self.assertRegex(frontend.stdout, r'- name: AUTH_URL\s+value: "http://portal\.example\.test:8443"')

    def test_shipped_profiles_have_no_wildcards(self):
        for profile in sorted((REPO / "examples").glob("values-*.yaml")):
            with self.subTest(profile=profile.name):
                command = ["helm", "template", "demo", str(CHART), "-f", str(profile)]
                rendered = subprocess.run(command, text=True, capture_output=True, check=False)
                self.assertEqual(rendered.returncode, 0, rendered.stderr)
                if "kubespaces-realm.json: |" not in rendered.stdout:
                    continue
                realm = rendered.stdout.split("kubespaces-realm.json: |", 1)[1].split("\n---", 1)[0]
                client = json.loads(realm)["clients"][0]
                for uri in client["redirectUris"] + client["webOrigins"]:
                    self.assertNotIn("*", uri)
                    self.assertNotEqual(uri, "+")

    def test_explicit_origin_takes_precedence(self):
        self.assert_client(
            ["https://portal.example.test:8443"],
            "frontend.publicUrl=https://portal.example.test:8443/",
            "ingress.enabled=true", "ingress.host=other.example.test",
        )

    def test_default_https_port_is_omitted(self):
        self.assert_client(["https://portal.example.test"], "frontend.publicUrl=https://portal.example.test:443/")

    def test_headless_keeps_device_flow(self):
        self.assert_client([], "frontend.enabled=false")

    def test_external_realm_is_not_rendered(self):
        rendered = render("keycloak.enabled=false", "oidc.issuerUrl=https://id.example.test", template=None)
        self.assertEqual(rendered.returncode, 0, rendered.stderr)
        self.assertNotIn("kubespaces-realm.json:", rendered.stdout)

    def test_production_requires_https_external_issuer(self):
        for issuer in ("", "http://id.example.test/realms/example", "https:///realms/example",
                       "https://user@id.example.test/realm", "https://id.example.test/realm?parameter",
                       "https://id.example.test/realm#fragment", "https://*.example.test/realm"):
            with self.subTest(issuer=issuer):
                result = render("deploymentMode=production", "keycloak.enabled=false",
                                f"oidc.issuerUrl={issuer}", template=None)
                self.assertNotEqual(result.returncode, 0)
                error = ("requires oidc.issuerUrl to be an absolute HTTPS issuer URL" if issuer
                         else "oidc.issuerUrl is required when keycloak.enabled=false")
                self.assertIn(error, result.stderr)

    def test_production_without_a_portal_still_requires_https_for_api(self):
        result = render("deploymentMode=production", "keycloak.enabled=false", "frontend.enabled=false",
                        "oidc.issuerUrl=http://id.example.test/realm", template=None)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("requires oidc.issuerUrl to be an absolute HTTPS issuer URL", result.stderr)

    def test_production_keeps_external_issuer_exact(self):
        issuer = "https://id.example.test:8443/realms/MixedCase"
        result = render("deploymentMode=production", "keycloak.enabled=false",
                        f"oidc.issuerUrl={issuer}", template=None)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("kubespaces-realm.json:", result.stdout)
        for name in ("KUBESPACES_OIDC_ISSUER_URL", "AUTH_KEYCLOAK_ISSUER"):
            self.assertIn(f'- name: {name}\n              value: "{issuer}"', result.stdout)

    def test_evaluation_accepts_local_http_issuer(self):
        issuer = "http://id.example.test:8080/auth/realms/kubespaces"
        result = render(f"oidc.issuerUrl={issuer}", template=None)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(f'value: "{issuer}"', result.stdout)

    def test_production_operator_only_needs_no_oidc(self):
        result = render("deploymentMode=production", "keycloak.enabled=false", "api.enabled=false",
                        "frontend.enabled=false", "operator.enabled=true", template=None)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("kind: CustomResourceDefinition", result.stdout)

    def test_origin_requires_exact_http_url(self):
        invalid_cases = (
            ("frontend.publicUrl=https://*.example.test",),
            ("frontend.publicUrl=https://portal.example.test/path",),
            ("frontend.publicUrl=https://portal.example.test?query",),
            ("frontend.publicUrl=https://user@portal.example.test",),
            ("frontend.publicUrl=ftp://portal.example.test",),
            ("ingress.enabled=true", "ingress.host=*.example.test"),
            ("gatewayApi.enabled=true", "gatewayApi.host=*.example.test"),
        )
        for values in invalid_cases:
            with self.subTest(values=values):
                rendered = render(*values)
                self.assertNotEqual(rendered.returncode, 0)
                self.assertIn("requires an exact portal HTTP(S) origin", rendered.stderr)


if __name__ == "__main__":
    unittest.main()
