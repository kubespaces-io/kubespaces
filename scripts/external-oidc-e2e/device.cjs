"use strict";

const assert = require("node:assert/strict");
const { spawn, spawnSync } = require("node:child_process");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { chromium } = require("playwright-core");

const [, , scratch, issuer, client, username, email, subject] = process.argv;
const binary = join(scratch, "kubespaces");
const api = "http://127.0.0.1:18081";
const origin = new URL(issuer).origin;

const apiErrors = new Map([
  ["invalid token", "token verification failed"],
  ["token has no subject", "token subject missing"],
  ["token not issued for this client", "client audience mismatch"],
  ["missing bearer token", "no bearer token"],
  ["missing authentication", "no API authentication"],
  ["internal server error", "API internal error"],
]);

// On failure only, independently ask the same local API about the ordinary
// fixture credential already cached by the CLI. This never satisfies the test:
// only a successful whoami with the expected identity can do that.
async function diagnoseIdentity() {
  let cached;
  try {
    cached = JSON.parse(readFileSync(join(scratch, "cli-config", "kubespaces", "credentials.json"), "utf8"));
  } catch {
    return "no readable CLI credential cache";
  }
  if (typeof cached.access_token !== "string" || !cached.access_token) return "no cached access token";
  const expiry = Date.parse(cached.expiry);
  const lifetime = !Number.isFinite(expiry) ? "unknown expiry" :
    expiry - Date.now() <= 30_000 ? "near or past expiry" : "not near expiry";
  try {
    const response = await fetch(api + "/api/v1/me", {
      headers: { Authorization: "Bearer " + cached.access_token },
      redirect: "error", signal: AbortSignal.timeout(10_000),
    });
    let label;
    if (!response.ok) {
      const problem = await response.json().catch(() => null);
      label = apiErrors.get(problem?.error);
    } else {
      await response.body?.cancel();
    }
    return `cached credential ${lifetime}; local API returned HTTP ${response.status}${label ? ` (${label})` : ""}`;
  } catch {
    return `cached credential ${lifetime}; local API request could not complete`;
  }
}

async function main() {
  let phase = "starting the CLI login";
  const login = spawn(binary, ["login", "--server", api, "--issuer", issuer, "--client-id", client], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  const result = new Promise((resolve) => {
    login.once("error", () => resolve(-1));
    login.once("exit", (code) => resolve(code ?? -1));
  });
  let prompt = "";
  login.stdout.setEncoding("utf8").on("data", (chunk) => { prompt += chunk; });
  let cliError = "";
  login.stderr.setEncoding("utf8").on("data", (chunk) => {
    cliError = (cliError + chunk).slice(-4096);
  });
  let browser;
  let page;
  try {
    let deviceUrl;
    for (let attempt = 0; attempt < 150; attempt++) {
      const match = prompt.match(/^[ \t]+(https:\/\/\S+)[ \t]*\r?\n/m);
      if (match) {
        deviceUrl = new URL(match[1]);
        break;
      }
      assert.equal(login.exitCode, null, "CLI exited before printing a verification URL");
      await new Promise((resolve) => setTimeout(resolve, 200));
    }
    assert.ok(deviceUrl, "CLI did not print a verification URL");
    assert.equal(deviceUrl.origin, origin);
    assert.ok(deviceUrl.pathname.startsWith("/realms/smoke/"));

    phase = "opening the local Keycloak verification page";
    const chrome = process.env.CHROME_BIN || "/usr/bin/google-chrome";
    browser = await chromium.launch({ executablePath: chrome, headless: true });
    page = await browser.newPage();
    page.setDefaultTimeout(20_000);
    await page.route("**/*", (route) =>
      new URL(route.request().url()).origin === origin ? route.continue() : route.abort());
    await page.goto(deviceUrl.href);

    const codeForm = page.locator("#kc-user-verify-device-user-code-form");
    if (await codeForm.isVisible()) {
      phase = "confirming the displayed device code";
      const code = deviceUrl.searchParams.get("user_code") ||
        prompt.match(/(?:enter the code|Confirm the code shown):\s*([A-Z0-9-]+)/i)?.[1];
      assert.ok(code, "no device code supplied by the CLI");
      await codeForm.locator("#device-user-code").fill(code);
      await codeForm.locator('input[type="submit"],button[type="submit"]').first().click();
    }

    phase = "signing in as the disposable realm member";
    const form = page.locator("#kc-form-login");
    await form.locator("#username").fill(username);
    await form.locator("#password").fill(readFileSync(join(scratch, "member-password"), "utf8"));
    await form.locator('input[type="submit"],button[type="submit"]').first().click();
    // The click can return while the next form is still loading. Wait for
    // Keycloak's actual success/consent/error state rather than a one-shot
    // visibility test followed by an opaque CLI polling timeout.
    phase = "waiting for Keycloak's confirmation or consent";
    const success = page.getByText("Device Login Successful", { exact: true });
    const approve = page.locator('form [name="accept"]');
    const loginError = page.locator("#input-error, .alert-error").first();
    const outcome = await Promise.any([
      success.waitFor({ state: "visible" }).then(() => "approved"),
      approve.waitFor({ state: "visible" }).then(() => "consent"),
      loginError.waitFor({ state: "visible" }).then(() => "login-error"),
    ]);
    if (outcome === "login-error") {
      phase = "Keycloak displayed a sign-in error";
      throw new Error("unexpected login error");
    }
    if (outcome === "consent") {
      phase = "approving and confirming the disposable device login";
      await approve.click();
      await success.waitFor({ state: "visible" });
    }
    console.log("Keycloak confirmed device verification in Chromium.");
    phase = "waiting for the CLI to receive its token";
    const deadline = AbortSignal.timeout(75_000);
    const code = await Promise.race([
      result,
      new Promise((resolve) => deadline.addEventListener("abort", () => resolve(-1), { once: true })),
    ]);
    assert.equal(code, 0, "CLI did not complete device login");
    phase = "verifying CLI identity through the KubeSpaces API";
    const identity = spawnSync(binary, ["whoami", "--server", api, "--output", "json"], {
      encoding: "utf8", timeout: 15_000, stdio: ["ignore", "pipe", "pipe"],
    });
    if (identity.status !== 0) {
      // Only emit a known failure label, never the child output.
      const stderr = identity.stderr?.trim() ?? "";
      const message = stderr.startsWith("Error: ") ? stderr.slice(7) : "";
      const rejection = apiErrors.get(message) ?? new Map([
        ["session expired — run 'kubespaces login'", "session expired"],
        ["not logged in — run 'kubespaces login'", "credential cache missing"],
      ]).get(message);
      const reason = rejection ?? (identity.error?.code === "ETIMEDOUT" ? "timeout" :
        message.startsWith("calling API:") ? "API transport error" :
        message.startsWith("decoding API response:") ? "API response decoding error" :
        /^API returned HTTP [1-5][0-9]{2}$/.test(message) ? message : "command failed");
      phase += ` (${reason}; whoami exit ${identity.status ?? "unavailable"})`;
      console.error("External CLI identity diagnostics: " + await diagnoseIdentity() + ".");
      throw new Error("whoami failed");
    }
    phase = "decoding the API identity JSON";
    const me = JSON.parse(identity.stdout);
    phase = "checking the API returned the fixture subject";
    assert.equal(me.subject, subject);
    phase = "checking the API returned the fixture email";
    assert.equal(me.email, email);
    phase = "checking the API returned non-admin member roles";
    assert.ok(Array.isArray(me.roles) && me.roles.includes("kubespaces-member"));
    assert.ok(!me.roles.includes("kubespaces-admin"));
    console.log("CLI device login succeeded against trusted external Keycloak; whoami returned the fixture member.");
  } catch {
    // Don't print browser/CLI errors containing the device URL or credentials.
    const allowed = cliError.match(/\b(expired_token|access_denied|invalid_grant|invalid_client|unauthorized_client|invalid_scope)\b/)?.[1];
    const cliStatus = login.exitCode === null ? "running" : `exit ${login.exitCode}`;
    console.error(`External CLI login did not pass while ${phase} (CLI ${cliStatus}${allowed ? `, ${allowed}` : ""}).`);
    process.exitCode = 1;
  } finally {
    if (login.exitCode === null) login.kill();
    await browser?.close();
  }
}

main().catch(() => { process.exitCode = 1; });
