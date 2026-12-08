"use strict";

const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { chromium } = require("playwright-core");

const [, , scratch, portal, issuer, client, username, email, subject] = process.argv;
const portalOrigin = new URL(portal).origin;
const keycloakOrigin = new URL(issuer).origin;
const authorizationEndpoint = issuer + "/protocol/openid-connect/auth";

async function main() {
  let phase = "launching Chromium";
  let browser;
  try {
    browser = await chromium.launch({
      executablePath: process.env.CHROME_BIN || "/usr/bin/google-chrome",
      headless: true,
    });
    const page = await browser.newPage();
    page.setDefaultTimeout(30_000);
    await page.route("**/*", (route) => {
      const origin = new URL(route.request().url()).origin;
      return origin === portalOrigin || origin === keycloakOrigin ? route.continue() : route.abort();
    });

    phase = "starting the portal's PKCE sign-in";
    await page.goto(portal);
    const [authorize] = await Promise.all([
      page.waitForRequest((request) => {
        const url = new URL(request.url());
        return request.isNavigationRequest() && url.origin + url.pathname === authorizationEndpoint;
      }),
      page.getByRole("button", { name: /Sign in with Keycloak/ }).click(),
    ]);
    const query = new URL(authorize.url()).searchParams;
    assert.equal(query.get("client_id"), client);
    assert.equal(query.get("redirect_uri"), portalOrigin + "/api/auth/callback/keycloak");
    assert.equal(query.get("code_challenge_method"), "S256");
    assert.ok(query.get("code_challenge") && query.get("state"));

    phase = "signing in with external Keycloak";
    await page.locator("#username").fill(username);
    await page.locator("#password").fill(readFileSync(join(scratch, "member-password"), "utf8"));
    await page.getByRole("button", { name: /^sign in$/i }).click();
    phase = "returning to the portal dashboard";
    await page.waitForURL(portalOrigin + "/dashboard");

    phase = "checking the HTTPS session cookie";
    const cookies = await page.context().cookies(portalOrigin);
    assert.ok(cookies.some(({ name, httpOnly, secure }) =>
      /^__Secure-authjs\.session-token(?:\.\d+)?$/.test(name) && httpOnly && secure));

    phase = "checking the authenticated API identity through the portal";
    // Use the signed-in page's network and CA trust, not Playwright's
    // separate HTTP client. This is the same path the real frontend uses.
    const { status, identity } = await page.evaluate(async () => {
      const response = await fetch("/portal-api/v1/me", {
        credentials: "same-origin", redirect: "error", cache: "no-store",
        signal: AbortSignal.timeout(10_000),
      });
      return { status: response.status, identity: response.ok ? await response.json() : null };
    });
    phase += " (HTTP " + status + ")";
    assert.equal(status, 200);
    assert.equal(identity.subject, subject);
    assert.equal(identity.email, email);
    assert.ok(Array.isArray(identity.roles) && identity.roles.includes("kubespaces-member"));
    assert.ok(!identity.roles.includes("kubespaces-admin"));
    console.log("Portal PKCE sign-in succeeded against trusted external Keycloak; the API returned the fixture member.");
  } catch {
    // Do not log callback URLs, parameters, cookies, credentials or identity payloads.
    console.error("External portal sign-in did not pass while " + phase + ".");
    process.exitCode = 1;
  } finally {
    await browser?.close();
  }
}

main().catch(() => { process.exitCode = 1; });
