const assert = require("node:assert/strict");
const { execFileSync, spawn } = require("node:child_process");
const { open, readFile } = require("node:fs/promises");
const { join } = require("node:path");
const { setTimeout: sleep } = require("node:timers/promises");
const { chromium } = require("playwright-core");

const { PORTAL_URL, KEYCLOAK_URL, SMOKE_PASSWORD, SMOKE_DIR, CHROME_BIN } = process.env;
for (const name of ["PORTAL_URL", "KEYCLOAK_URL", "SMOKE_PASSWORD", "SMOKE_DIR", "CHROME_BIN"]) {
  assert.ok(process.env[name], `Missing ${name}`);
}
const { SMOKE_QUOTA_CPU, SMOKE_QUOTA_MEMORY, SMOKE_QUOTA_STORAGE } = process.env;
assert.ok(SMOKE_QUOTA_CPU && SMOKE_QUOTA_MEMORY && SMOKE_QUOTA_STORAGE, "Missing configured smoke quotas");
const tenant = "portal-e2e";
const tenantNamespace = `kubespaces-tenant-${tenant}`;
const hostKubectl = (...args) => execFileSync("kubectl", args, { encoding: "utf8", timeout: 330_000 }).trim();

async function main() {
  const browser = await chromium.launch({ executablePath: CHROME_BIN });
  let phase = "loading portal";
  let forward;
  let page;
  const nav = [];
  function route(url) {
    const { origin, pathname } = new URL(url);
    if (origin === KEYCLOAK_URL) {
      return pathname.endsWith("/protocol/openid-connect/auth") ? "Keycloak authorize" : "Keycloak";
    }
    if (origin !== PORTAL_URL) {
      // Origins contain no path, OAuth codes, state, or user information.
      return `other origin (${origin})`;
    }
    if (pathname.startsWith("/api/auth/error")) return "portal auth error";
    if (pathname.startsWith("/api/auth/callback/")) return "portal OIDC callback";
    if (pathname === "/dashboard") return "portal dashboard";
    return "portal";
  }
  try {
    page = await browser.newPage({ acceptDownloads: true });
    page.on("response", (response) => {
      if (response.request().isNavigationRequest()) {
        let hop = `${route(response.url())} HTTP ${response.status()}`;
        const location = response.headers().location;
        if (location && response.status() >= 300 && response.status() < 400) {
          hop += ` to ${route(new URL(location, response.url()).href)}`;
        }
        nav.push(hop);
        if (nav.length > 10) nav.shift();
      }
    });
    page.setDefaultTimeout(30_000);
    await page.goto(PORTAL_URL);
    phase = "following the portal redirect to Keycloak";
    await page.getByRole("button", { name: /Sign in with Keycloak/ }).click();
    await page.waitForURL((url) => url.origin === KEYCLOAK_URL && url.pathname.startsWith("/auth/realms/kubespaces/"));
    phase = "filling the Keycloak sign-in form";
    await page.locator("#username").fill("portal-smoke");
    await page.locator("#password").fill(SMOKE_PASSWORD);
    phase = "submitting the Keycloak sign-in form";
    await page.getByRole("button", { name: /^sign in$/i }).click();
    phase = "returning from Keycloak to the signed-in dashboard";
    await page.waitForURL(`${PORTAL_URL}/dashboard`);
    console.log("Browser sign-in with bundled Keycloak passed.");

    phase = "creating tenant from the portal";
    await page.goto(`${PORTAL_URL}/tenants`);
    await page.getByRole("button", { name: "New tenant" }).click();
    await page.locator("#tenant-name").fill(tenant);
    await page.getByRole("button", { name: "Create tenant", exact: true }).click();
    await page.waitForURL(`${PORTAL_URL}/tenants/${tenant}`);
    const downloadButton = page.getByRole("button", { name: "Download kubeconfig" });
    phase = "waiting for Tenant Ready and downloading its kubeconfig";
    await downloadButton.click({ timeout: 450_000, trial: true });
    const download = page.waitForEvent("download");
    await downloadButton.click();
    const kubeconfig = join(SMOKE_DIR, "guest.kubeconfig");
    await (await download).saveAs(kubeconfig);
    assert.equal(hostKubectl("get", "tenant", tenant, "-o", "jsonpath={.status.phase}"), "Ready");
    console.log("Portal created a Ready tenant and downloaded its kubeconfig.");

    phase = "checking the tenant's configured quota and limit range";
    const quota = JSON.parse(hostKubectl("-n", tenantNamespace, "get", "resourcequota", `${tenant}-quota`, "-o", "json"));
    assert.deepEqual(quota.spec.hard, {
      "limits.cpu": SMOKE_QUOTA_CPU,
      "limits.memory": SMOKE_QUOTA_MEMORY,
      "requests.cpu": SMOKE_QUOTA_CPU,
      "requests.memory": SMOKE_QUOTA_MEMORY,
      "requests.storage": SMOKE_QUOTA_STORAGE,
    });
    const limitRange = JSON.parse(hostKubectl("-n", tenantNamespace, "get", "limitrange", `${tenant}-limits`, "-o", "json"));
    assert.ok(limitRange.spec.limits.some((limit) => limit.type === "Container" &&
      limit.default?.cpu && limit.default?.memory && limit.defaultRequest?.cpu && limit.defaultRequest?.memory));
    console.log("The operator applied the configured host quota and container defaults to the portal-created tenant.");

    phase = "connecting to the guest with its downloaded kubeconfig";
    const logPath = join(SMOKE_DIR, "guest-forward.log");
    const log = await open(logPath, "w", 0o600);
    forward = spawn("kubectl", ["-n", tenantNamespace, "port-forward", "--address", "127.0.0.1", `svc/${tenant}`, ":443"],
      { stdio: ["ignore", log.fd, log.fd] });
    await log.close();
    let port;
    for (let i = 0; i < 80 && !port && forward.exitCode === null; i++) {
      port = (await readFile(logPath, "utf8")).match(/Forwarding from 127\.0\.0\.1:(\d+)/)?.[1];
      if (!port) await sleep(250);
    }
    assert.ok(port, "Tenant port-forward did not get a local port");
    const guest = (...args) => hostKubectl("--kubeconfig", kubeconfig, "--server", `https://127.0.0.1:${port}`,
      "--insecure-skip-tls-verify", "--request-timeout=20s", ...args);
    assert.equal(guest("get", "namespace", "kube-system", "-o", "name"), "namespace/kube-system");
    assert.equal(guest("create", "configmap", "portal-smoke", "--from-literal=verified=ok", "-o", "name"), "configmap/portal-smoke");
    assert.equal(guest("get", "configmap", "portal-smoke", "-o", "jsonpath={.data.verified}"), "ok");
    console.log("Guest kubectl read and wrote data using the portal-downloaded kubeconfig.");

    phase = "deleting the tenant through the portal";
    await page.getByRole("button", { name: "Delete tenant", exact: true }).click();
    await page.locator("#delete-confirm").fill(tenant);
    await page.getByRole("dialog").getByRole("button", { name: "Delete tenant", exact: true }).click();
    await page.waitForURL(`${PORTAL_URL}/tenants`);
    for (let i = 0; i < 150; i++) {
      const remaining = hostKubectl("get", `tenant/${tenant}`, `namespace/${tenantNamespace}`, "--ignore-not-found", "-o", "name");
      if (!remaining) {
        console.log("Portal deletion removed the Tenant and its host namespace.");
        return;
      }
      await sleep(2_000);
    }
    throw new Error("Tenant resources remained after deletion");
  } catch (error) {
    // Don't print browser URLs, traffic, or action logs: they may carry OIDC material.
    if (page) {
      console.error(`Navigation summary: ${nav.join(" → ") || "none observed"}; ended at ${route(page.url())}`);
    }
    throw new Error(`Smoke test failed while ${phase}: ${error.name}`);
  } finally {
    forward?.kill();
    await browser.close();
  }
}

main().catch((error) => {
  console.error(error.message);
  process.exitCode = 1;
});
