import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/preact";
import { DeleteDialog } from "../src/components/DeleteDialog";
import { AuthProvider } from "../src/state/auth";

function mockFetch(handler: (input: RequestInfo, init?: RequestInit) => unknown) {
  return (input: RequestInfo, init?: RequestInit) => {
    const out = handler(input, init);
    if (out instanceof Response) return Promise.resolve(out);
    return Promise.resolve(
      new Response(JSON.stringify(out), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      })
    );
  };
}

function jsonError(status: number, message: string): Response {
  return new Response(JSON.stringify({ error: { message } }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const report = (over = {}) => ({
  dry_run: true,
  counts: { runs: 1, tasks: 1 },
  task_ids: ["T1"],
  run_ids: ["R1"],
  working_roots: ["/wr/r1"],
  working_roots_removed: 0,
  filesystem_errors: [],
  ...over,
});

const reportContent = () => document.querySelector(".delete-report")?.textContent ?? "";

function wrap(ui: preact.ComponentChildren) {
  return <AuthProvider initial={{ token: "tok", subject: "op", role: "operator" }}>{ui}</AuthProvider>;
}

beforeEach(() => {
  vi.restoreAllMocks();
  globalThis.fetch = vi.fn() as unknown as typeof fetch;
});

describe("DeleteDialog", () => {
  it("fetches a dry-run preview on open and renders counts and ids", async () => {
    const calls: { url: string; method: string }[] = [];
    globalThis.fetch = mockFetch((input, init) => {
      calls.push({ url: String(input), method: init?.method ?? "GET" });
      return report();
    }) as typeof fetch;

    render(
      wrap(
        <DeleteDialog
          instanceID="i1"
          targets={[{ taskID: "T1", retryIndex: 0 }]}
          onClose={() => {}}
          onDone={() => {}}
        />
      )
    );
    await waitFor(() => expect(reportContent()).toContain("runs: 1"));
    expect(calls).toEqual([
      { url: "/api/console/instances/i1/tasks/T1/runs/0?dry_run=true", method: "DELETE" },
    ]);
    // counts and ids rendered
    expect(reportContent()).toContain("tasks: 1");
    expect(reportContent()).toContain("task ids:\nT1");
    expect(reportContent()).toContain("run ids:\nR1");
    expect(reportContent()).toContain("working roots to remove:\n/wr/r1");
  });

  it("dismiss deletes nothing", async () => {
    const fetchMock = vi.fn(
      mockFetch(() => report()) as unknown as typeof fetch
    );
    globalThis.fetch = fetchMock as unknown as typeof fetch;
    let closed = false;
    render(
      wrap(
        <DeleteDialog
          instanceID="i1"
          targets={[{ taskID: "T1" }]}
          onClose={() => (closed = true)}
          onDone={() => {}}
        />
      )
    );
    await waitFor(() => expect(reportContent()).toContain("runs:"));
    fireEvent.click(screen.getByText("Cancel"));
    expect(closed).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1); // preview only
  });

  it("confirm issues the real (non-dry-run) delete and calls onDone", async () => {
    const calls: { url: string }[] = [];
    const onDone = vi.fn();
    const onClose = vi.fn();
    globalThis.fetch = mockFetch((input) => {
      const url = String(input);
      calls.push({ url });
      return url.includes("dry_run") ? report() : report({ dry_run: false });
    }) as typeof fetch;

    render(
      wrap(
        <DeleteDialog
          instanceID="i1"
          targets={[{ taskID: "T1" }]}
          onClose={onClose}
          onDone={onDone}
        />
      )
    );
    await waitFor(() => expect(reportContent()).toContain("runs:"));
    fireEvent.click(screen.getByText("Delete", { selector: "button" }));
    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(onClose).toHaveBeenCalled();
    expect(calls).toEqual([
      { url: "/api/console/instances/i1/tasks/T1?dry_run=true" },
      { url: "/api/console/instances/i1/tasks/T1" },
    ]);
  });

  it("aggregates previews across multiple targets", async () => {
    globalThis.fetch = mockFetch((input) => {
      const url = String(input);
      const rep = url.includes("tasks/T1/")
        ? report()
        : report({ task_ids: ["T2"], run_ids: ["R2"], working_roots: ["/wr/r2"] });
      return rep;
    }) as typeof fetch;

    render(
      wrap(
        <DeleteDialog
          instanceID="i1"
          targets={[
            { taskID: "T1", retryIndex: 1 },
            { taskID: "T2", retryIndex: 1 },
          ]}
          onClose={() => {}}
          onDone={() => {}}
        />
      )
    );
    await waitFor(() => expect(reportContent()).toContain("R1"));
    expect(document.querySelector(".delete-dialog h3")?.textContent).toMatch(/2 runs/);
    expect(reportContent()).toContain("R1");
    expect(reportContent()).toContain("R2");
  });

  it("surfaces a failed preview and keeps Delete disabled", async () => {
    globalThis.fetch = mockFetch(() => jsonError(500, "upstream down")) as typeof fetch;
    render(
      wrap(
        <DeleteDialog
          instanceID="i1"
          targets={[{ taskID: "T1" }]}
          onClose={() => {}}
          onDone={() => {}}
        />
      )
    );
    await waitFor(() => screen.getByText(/Preview failed: upstream down/));
    const btn = screen.getByText("Delete", { selector: "button" }) as HTMLButtonElement;
    expect(btn.disabled).toBe(true);
  });

  it("shows a busy state and surfaces partial delete failures", async () => {
    const calls: string[] = [];
    globalThis.fetch = mockFetch((input) => {
      const url = String(input);
      calls.push(url);
      if (url.includes("dry_run")) return report();
      if (url.includes("tasks/T1")) return jsonError(409, "run did not reach a terminal state");
      return report({ dry_run: false });
    }) as typeof fetch;
    const onDone = vi.fn();

    render(
      wrap(
        <DeleteDialog
          instanceID="i1"
          targets={[{ taskID: "T1" }, { taskID: "T2" }]}
          onClose={() => {}}
          onDone={onDone}
        />
      )
    );
    await waitFor(() => expect(reportContent()).toContain("runs:"));
    fireEvent.click(screen.getByText("Delete", { selector: "button" }));
    // first target failed, second still attempted
    await waitFor(() => expect(calls.filter((u) => !u.includes("dry_run")).length).toBe(2));
    await waitFor(() =>
      expect(document.querySelector(".delete-failures")?.textContent).toContain(
        "T1: run did not reach a terminal state"
      )
    );
    expect(onDone).not.toHaveBeenCalled();
  });

  it("continues past a failing target and deletes the remaining ones", async () => {
    const onDone = vi.fn();
    globalThis.fetch = mockFetch((input) => {
      const url = String(input);
      if (url.includes("dry_run")) return report();
      if (url.includes("tasks/T1")) return jsonError(500, "upstream down");
      return report({ dry_run: false });
    }) as typeof fetch;

    render(
      wrap(
        <DeleteDialog
          instanceID="i1"
          targets={[{ taskID: "T1", retryIndex: 0 }, { taskID: "T2", retryIndex: 0 }]}
          onClose={() => {}}
          onDone={onDone}
        />
      )
    );
    await waitFor(() => expect(reportContent()).toContain("runs:"));
    fireEvent.click(screen.getByText("Delete", { selector: "button" }));
    await waitFor(() =>
      expect(document.querySelector(".delete-failures")?.textContent).toContain("T1/r0: upstream down")
    );
    expect(onDone).not.toHaveBeenCalled(); // partial failure suppresses onDone
  });
});
