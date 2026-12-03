// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { CreateTenantInput, Tenant } from "@/lib/types";
import { CreateTenantDialog } from "./CreateTenantDialog";

const { push } = vi.hoisted(() => ({ push: vi.fn() }));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push }),
}));

afterEach(cleanup);

const tenant: Tenant = {
  name: "demo",
  displayName: "Demo",
  owner: "owner@example.test",
  phase: "Pending",
  message: "",
  resources: { memory: "4Gi" },
  createdAt: "2026-01-01T00:00:00Z",
};

function showDialog() {
  const onCreate = vi.fn<(input: CreateTenantInput) => Promise<Tenant>>()
    .mockResolvedValue(tenant);
  const onClose = vi.fn();
  render(<CreateTenantDialog open onClose={onClose} onCreate={onCreate} />);
  return { onCreate, onClose };
}

describe("Create Tenant dialog", () => {
  it("reports invalid names and does not create a tenant", () => {
    const { onCreate } = showDialog();
    const name = screen.getByRole("textbox", { name: "Name" });
    fireEvent.change(name, { target: { value: "Not_valid" } });
    fireEvent.click(screen.getByRole("button", { name: "Create tenant" }));

    expect(screen.getByRole("alert").textContent).toContain("Lowercase letters");
    expect(name.getAttribute("aria-invalid")).toBe("true");
    expect(onCreate).not.toHaveBeenCalled();
  });

  it("submits a trimmed optional quota and navigates to the tenant", async () => {
    const { onCreate, onClose } = showDialog();
    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), {
      target: { value: "demo" },
    });
    fireEvent.change(screen.getByRole("textbox", { name: "Display name" }), {
      target: { value: " Demo " },
    });
    fireEvent.change(screen.getByRole("textbox", { name: "Memory" }), {
      target: { value: " 4Gi " },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create tenant" }));

    await waitFor(() => expect(push).toHaveBeenCalledWith("/tenants/demo"));
    expect(onCreate).toHaveBeenCalledWith({
      name: "demo",
      displayName: "Demo",
      resources: { memory: "4Gi" },
    });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("keeps the dialog open when creation fails", async () => {
    const { onCreate, onClose } = showDialog();
    onCreate.mockRejectedValueOnce(new Error("A tenant with this name exists"));
    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), {
      target: { value: "demo" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create tenant" }));

    expect((await screen.findByRole("alert")).textContent).toContain("A tenant with this name exists");
    expect(onClose).not.toHaveBeenCalled();
    expect(push).not.toHaveBeenCalled();
  });
});
