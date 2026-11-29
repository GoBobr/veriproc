import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/preact";
import { StationRow } from "../src/components/StationRow";
import { AuthProvider } from "../src/state/auth";
import type { DashboardStationRow, Role } from "../src/api/types";

function row(): DashboardStationRow {
  return {
    station_id: "st-a",
    station_name: "Station A",
    paused: false,
    running_count: 1,
    queued_count: 0,
    counts: { success: 4, failure: 1 },
    overflow: 2,
    slots: [
      { kind: "running", task_id: "t-1", retry_index: 0 },
      { kind: "completed", task_id: "t-2", retry_index: 0 },
      { kind: "failed", task_id: "t-3", retry_index: 1 },
      { kind: "empty", retry_index: 0 },
    ],
  };
}

function wrap(role: Role, ui: preact.ComponentChildren) {
  return (
    <AuthProvider initial={{ token: "tok", subject: "alice", role }}>{ui}</AuthProvider>
  );
}

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("StationRow", () => {
  it("renders one slot per entry, counters and overflow", () => {
    render(wrap("viewer", <StationRow instanceID="inst" row={row()} onChanged={() => {}} />));
    expect(screen.getAllByRole("button").filter((b) => b.classList.contains("slot"))).toHaveLength(4);
    expect(screen.getByText("+2")).toBeInTheDocument();
    expect(screen.getByText("✓ 4")).toBeInTheDocument();
    expect(screen.getByText("✗ 1")).toBeInTheDocument();
  });

  it("station context menu is read-only for viewers", () => {
    render(wrap("viewer", <StationRow instanceID="inst" row={row()} onChanged={() => {}} />));
    const label = screen.getByText("Station A");
    fireEvent.contextMenu(label);
    expect(screen.getByText(/Read-only/i)).toBeInTheDocument();
    expect(screen.queryByText(/Pause station/)).not.toBeInTheDocument();
  });

  it("operators see pause and submit actions", () => {
    render(wrap("operator", <StationRow instanceID="inst" row={row()} onChanged={() => {}} />));
    fireEvent.contextMenu(screen.getByText("Station A"));
    expect(screen.getByText("Pause station")).toBeInTheDocument();
    expect(screen.getByText("Submit task…")).toBeInTheDocument();
    expect(screen.getByText("Hide all failed")).toBeInTheDocument();
  });

  it("operator slot menu offers retry+hide on failed runs", () => {
    render(wrap("operator", <StationRow instanceID="inst" row={row()} onChanged={() => {}} />));
    const slots = document.querySelectorAll(".slot");
    fireEvent.contextMenu(slots[2]); // failed
    expect(screen.getByText("Retry task")).toBeInTheDocument();
    expect(screen.getByText("Hide from view")).toBeInTheDocument();
  });

  it("station menu offers cancel-all only with non-terminal work", () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn(() =>
      Promise.resolve(
        new Response(JSON.stringify({ station_id: "st-a", cancelled: 1, skipped: 0, failed: 0 }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })
      )
    ) as unknown as typeof fetch;
    const onChanged = vi.fn();

    render(wrap("operator", <StationRow instanceID="inst" row={row()} onChanged={onChanged} />));
    fireEvent.contextMenu(screen.getByText("Station A"));
    const item = screen.getByText("Cancel all running");
    fireEvent.click(item);
    expect(calls.length).toBe(0);
    return waitFor(() => {
      expect(onChanged).toHaveBeenCalled();
    });
  });

  it("cancel-all is absent for viewers and without non-terminal work", () => {
    const { unmount } = render(wrap("viewer", <StationRow instanceID="inst" row={row()} onChanged={() => {}} />));
    fireEvent.contextMenu(screen.getByText("Station A"));
    expect(screen.queryByText("Cancel all running")).not.toBeInTheDocument();
    unmount();

    const idle: DashboardStationRow = {
      ...row(),
      running_count: 0,
      queued_count: 0,
      slots: [{ kind: "completed", task_id: "t-2", retry_index: 0 }],
    };
    render(wrap("operator", <StationRow instanceID="inst" row={idle} onChanged={() => {}} />));
    fireEvent.contextMenu(screen.getByText("Station A"));
    expect(screen.queryByText("Cancel all running")).not.toBeInTheDocument();
  });

  it("slot menu offers Delete task… on running and terminal slots, opening the dialog", async () => {
    globalThis.fetch = vi.fn(() =>
      Promise.resolve(
        new Response(
          JSON.stringify({
            dry_run: true,
            counts: { tasks: 1, runs: 1 },
            task_ids: ["t-1"],
            run_ids: ["r-1"],
            working_roots: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        )
      )
    ) as unknown as typeof fetch;
    const onChanged = vi.fn();

    render(wrap("operator", <StationRow instanceID="inst" row={row()} onChanged={onChanged} />));
    const slots = document.querySelectorAll(".slot");
    // running slot
    fireEvent.contextMenu(slots[0]);
    const del = screen.getByText("Delete task…");
    fireEvent.click(del);
    await waitFor(() => expect(document.querySelector(".delete-report")?.textContent).toContain("runs:"));
    // the dry-run preview hit the task relay
    const url = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls[0][0];
    expect(String(url)).toContain("/api/console/instances/inst/tasks/t-1?dry_run=true");
    // dismiss leaves station state unchanged
    fireEvent.click(screen.getByText("Cancel"));
    expect(onChanged).not.toHaveBeenCalled();

    // completed slot also offers delete
    fireEvent.contextMenu(slots[1]);
    expect(screen.getByText("Delete task…")).toBeInTheDocument();
  });
});
