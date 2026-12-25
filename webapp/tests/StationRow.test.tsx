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
      { kind: "running", run_id: "run-t1-r0", task_id: "t-1", retry_index: 0 },
      { kind: "completed", run_id: "run-t2-r0", task_id: "t-2", retry_index: 0 },
      { kind: "failed", run_id: "run-t3-r1", task_id: "t-3", retry_index: 1 },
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

  it("station label is a same-window anchor rather than a new tab", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    render(wrap("viewer", <StationRow instanceID="inst" row={row()} onChanged={() => {}} />));
    const label = screen.getByText("Station A").closest("a");
    expect(label).toBeTruthy();
    expect(label!.getAttribute("href")).toBe("#/instances/inst/stations/st-a");
    expect(label!.getAttribute("target")).toBeNull();
    expect(open).not.toHaveBeenCalledWith("#/instances/inst/stations/st-a", "_blank");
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

  it("cancel-all is absent for viewers, idle stations, and accepted no-run work", () => {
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
    const idleRender = render(wrap("operator", <StationRow instanceID="inst" row={idle} onChanged={() => {}} />));
    fireEvent.contextMenu(screen.getByText("Station A"));
    expect(screen.queryByText("Cancel all running")).not.toBeInTheDocument();
    idleRender.unmount();

    const heldOnly: DashboardStationRow = {
      ...row(),
      running_count: 0,
      queued_count: 1,
      slots: [{ kind: "queued", task_id: "held", state: "accepted" }],
    };
    render(wrap("operator", <StationRow instanceID="inst" row={heldOnly} onChanged={() => {}} />));
    fireEvent.contextMenu(screen.getByText("Station A"));
    expect(screen.queryByText("Cancel all running")).not.toBeInTheDocument();
  });

  it("accepted task-only queued box has no run action and opens task without a retry", async () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    const held: DashboardStationRow = {
      ...row(),
      paused: true,
      running_count: 0,
      queued_count: 1,
      slots: [
        { kind: "queued", task_id: "held-task", state: "accepted" },
      ],
    };
    render(wrap("operator", <StationRow instanceID="inst" row={held} onChanged={() => {}} />));
    const slot = document.querySelector('.slot[data-task="held-task"]') as HTMLButtonElement;
    expect(slot).toBeTruthy();
    expect(slot.dataset.taskOnly).toBe("true");
    expect(slot.title).toContain("no run yet");
    expect(slot.title).not.toContain("r0");

    fireEvent.contextMenu(slot);
    expect(screen.getByText("Delete task…")).toBeInTheDocument();
    expect(screen.getByText("Open task page")).toBeInTheDocument();
    expect(screen.queryByText("Cancel run")).not.toBeInTheDocument();
    expect(screen.queryByText("Retry task")).not.toBeInTheDocument();
    expect(screen.queryByText("Hide from view")).not.toBeInTheDocument();

    fireEvent.click(slot);
    expect(open).toHaveBeenCalledWith("#/instances/inst/tasks/held-task", "_blank");
    expect(String(open.mock.calls[0][0])).not.toContain("/runs/0");
  });

  it("failed runless task box has retry but no cancel or fabricated run link", async () => {
    const calls: string[] = [];
    globalThis.fetch = vi.fn((input: RequestInfo) => {
      calls.push(String(input));
      return Promise.resolve(
        new Response(JSON.stringify({ hidden: true, task_id: "failed-no-run", task_only: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        })
      );
    }) as unknown as typeof fetch;
    const failed: DashboardStationRow = {
      ...row(),
      slots: [
        { kind: "failed", task_id: "failed-no-run", state: "failed" },
      ],
    };
    render(wrap("operator", <StationRow instanceID="inst" row={failed} onChanged={() => {}} />));
    const slot = document.querySelector('.slot[data-task="failed-no-run"]') as HTMLButtonElement;
    expect(slot.dataset.taskOnly).toBe("true");
    expect(slot.title).toContain("no run yet");
    fireEvent.contextMenu(slot);
    expect(screen.getByText("Retry task")).toBeInTheDocument();
    expect(screen.getByText("Delete task…")).toBeInTheDocument();
    expect(screen.queryByText("Cancel run")).not.toBeInTheDocument();

    fireEvent.click(screen.getByText("Hide from view"));
    await waitFor(() =>
      expect(calls.some((url) => url.includes("/tasks/failed-no-run/hide?station_id=st-a"))).toBe(true)
    );
    expect(calls.some((url) => url.includes("/runs/0/"))).toBe(false);

    fireEvent.contextMenu(slot);
    fireEvent.click(screen.getByText("Open task page"));
    expect(location.hash).toBe("#/instances/inst/tasks/failed-no-run");
  });

  it("a real r0 without run_id remains run-backed and keeps run actions", () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    const real: DashboardStationRow = {
      ...row(),
      running_count: 0,
      queued_count: 1,
      slots: [
        { kind: "queued", task_id: "r0-no-internal-id", retry_index: 0, state: "ready" },
      ],
    };
    render(wrap("operator", <StationRow instanceID="inst" row={real} onChanged={() => {}} />));
    const slot = document.querySelector('.slot[data-task="r0-no-internal-id"]') as HTMLButtonElement;
    expect(slot.dataset.taskOnly).toBeUndefined();
    expect(slot.title).toContain("r0");
    fireEvent.contextMenu(screen.getByText("Station A"));
    expect(screen.getByText("Cancel all running")).toBeInTheDocument();
    fireEvent.contextMenu(slot);
    expect(screen.getByText("Cancel run")).toBeInTheDocument();
    fireEvent.click(slot);
    expect(open).toHaveBeenCalledWith("#/instances/inst/tasks/r0-no-internal-id/runs/0", "_blank");
  });

  it("offers one push action per downstream station and keeps force only in the dialog", async () => {
    globalThis.fetch = vi.fn(() =>
      Promise.resolve(
        new Response(
          JSON.stringify({
            task_id: "t-1",
            start: "2026-10-22T10:00:00Z",
            end: "2026-10-22T10:15:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        )
      )
    ) as unknown as typeof fetch;
    const downstreamRow: DashboardStationRow = {
      ...row(),
      downstream: ["st-b", "st-c"],
    };
    render(wrap("operator", <StationRow instanceID="inst" row={downstreamRow} onChanged={() => {}} />));
    const slots = document.querySelectorAll(".slot");
    fireEvent.contextMenu(slots[0]);
    expect(screen.getByText("Push to st-b")).toBeInTheDocument();
    expect(screen.getByText("Push to st-c")).toBeInTheDocument();
    expect(screen.queryByText(/Push to st-b \(force\)/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Push to st-c \(force\)/)).not.toBeInTheDocument();
    expect(screen.queryByText(/force/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByText("Push to st-b"));
    await waitFor(() =>
      expect(screen.getByText(/force \(ignore idempotency\)/)).toBeInTheDocument()
    );
    const checkbox = screen.getByText(/force \(ignore idempotency\)/).querySelector("input") as HTMLInputElement;
    expect(checkbox.type).toBe("checkbox");
    expect(checkbox.checked).toBe(false);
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
