import { describe, expect, it, vi } from "vitest";

import middleware from "./middleware";

vi.mock("@/auth", () => ({
  // Exercise the guard itself rather than initialize Auth.js and Keycloak.
  auth: (handler: unknown) => handler,
}));

type GuardRequest = { auth: object | null; nextUrl: URL };
const guard = middleware as unknown as (request: GuardRequest) => Response | undefined;

describe("authentication guard", () => {
  const nextUrl = new URL("https://portal.example.test/tenants/example");

  it("redirects an unauthenticated request to the same-origin sign-in page", () => {
    const response = guard({ auth: null, nextUrl });

    expect(response?.status).toBe(302);
    expect(response?.headers.get("location")).toBe("https://portal.example.test/");
  });

  it("lets a request with an Auth.js session continue", () => {
    expect(guard({ auth: {}, nextUrl })).toBeUndefined();
  });
});
