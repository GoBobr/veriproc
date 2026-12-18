import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/preact";
import { PushDownstreamDialog } from "../src/components/PushDownstreamDialog";
import { AuthProvider } from "../src/state/auth";

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

beforeEach(() => {
  vi.restoreAllMocks();
  globalThis.fetch = vi.fn(() =>
    Promise.resolve(json({
      task_id: "t-1",
      start: "2026-10-22T10:00:00Z",
      end: "2026-10-22T10:15:00Z",
    }))
  ) as unknown as typeof fetch;
});

describe("PushDownstreamDialog", () => {
  it("submits force only when selected in the dialog", async () => {
    const onSubmit = vi.fn(() => Promise.resolve());
    const onClose = vi.fn();
    render(
      <AuthProvider initial={{ token: "tok", subject: "op", role: "operator" }}>
        <PushDownstreamDialog
          instanceID="inst"
          taskID="t-1"
          targetStationID="st-b"
          onClose={onClose}
          onSubmit={onSubmit}
        />
      </AuthProvider>
    );
    await waitFor(() => expect(screen.getByDisplayValue("2026-10-22T10:00:00Z")).toBeInTheDocument());
    const checkbox = screen.getByText(/force \(ignore idempotency\)/).querySelector("input") as HTMLInputElement;
    expect(checkbox.checked).toBe(false);
    fireEvent.click(checkbox);
    expect(checkbox.checked).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith("st-b", {
      start: "2026-10-22T10:00:00Z",
      end: "2026-10-22T10:15:00Z",
      force: true,
    }));
    expect(onClose).toHaveBeenCalled();
  });
});
