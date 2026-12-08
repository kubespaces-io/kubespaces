import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  createTenant,
  deleteTenant,
  getTenant,
  listTenants,
  updateOrganization,
  updateProjectQuotas,
} from "./api";

const fetchMock = vi.fn<typeof fetch>();

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

describe("frontend API client", () => {
  it("encodes tenant names in URL paths", async () => {
    const tenant = { name: "example" };
    fetchMock.mockResolvedValue(Response.json(tenant));

    await expect(getTenant("hello/world?")).resolves.toEqual(tenant);
    expect(fetchMock).toHaveBeenCalledWith(
      "/portal-api/v1/tenants/hello%2Fworld%3F",
      { headers: { Accept: "application/json" } },
    );
  });

  it("posts tenant details as JSON", async () => {
    const input = { name: "example", resources: { cpu: "2", memory: "4Gi" } };
    fetchMock.mockResolvedValue(Response.json(input, { status: 201 }));

    await expect(createTenant(input)).resolves.toEqual(input);
    expect(fetchMock).toHaveBeenCalledWith("/portal-api/v1/tenants", {
      method: "POST",
      headers: { Accept: "application/json", "Content-Type": "application/json" },
      body: JSON.stringify(input),
    });
  });

  const organization = { name: "New name" };
  const quotas = { maxTenants: 10, maxCompute: 20, maxMemoryGb: 40 };

  it.each([
    {
      method: "PUT",
      path: "/portal-api/v1/organizations/org-1",
      data: organization,
      invoke: () => updateOrganization("org-1", organization),
    },
    {
      method: "PATCH",
      path: "/portal-api/v1/projects/project-1/quotas",
      data: quotas,
      invoke: () => updateProjectQuotas("project-1", quotas),
    },
  ])("sends $method requests with JSON bodies", async ({ method, path, data, invoke }) => {
    fetchMock.mockResolvedValue(Response.json(data));

    await expect(invoke()).resolves.toEqual(data);
    expect(fetchMock).toHaveBeenCalledWith(path, {
      method,
      headers: { Accept: "application/json", "Content-Type": "application/json" },
      body: JSON.stringify(data),
    });
  });

  it.each([202, 204])("handles empty HTTP %i responses", async (status) => {
    fetchMock.mockResolvedValue(new Response(null, { status }));

    await expect(deleteTenant("example")).resolves.toBeUndefined();
    expect(fetchMock).toHaveBeenCalledWith(
      "/portal-api/v1/tenants/example",
      expect.objectContaining({ method: "DELETE" }),
    );
  });

  it("reports authenticated-session expiry with an actionable message", async () => {
    fetchMock.mockResolvedValue(Response.json({ error: "unauthenticated" }, { status: 401 }));

    await expect(listTenants()).rejects.toMatchObject({
      name: "ApiError",
      status: 401,
      message: "Your session has expired — please sign in again.",
    });
  });

  it("falls back to the HTTP status when the error is not JSON", async () => {
    fetchMock.mockResolvedValue(new Response("Bad gateway", { status: 502 }));

    await expect(listTenants()).rejects.toMatchObject({
      name: "ApiError",
      status: 502,
      message: "Request failed (502)",
    });
  });
});
