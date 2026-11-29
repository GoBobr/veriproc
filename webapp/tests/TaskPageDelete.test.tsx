import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/preact";
import { TaskPage } from "../src/pages/TaskPage";
import { AuthProvider } from "../src/state/auth";

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

function mockAPI(taskState: string, runState: string) {
  const calls: { method: string; url: string }[] = [];
  const task = {
    task_id: "t-1",
    station_id: "scecli",
    state: taskState,
    start: "2026-10-22T10:00:00Z",
    end: "2026-10-22T10:15:00Z",
    created_at: "2026-10-22T10:00:00Z",
  };
  const run = {
    run_id: "r-1",
    task_id: "t-1",
    retry_index: 0,
    state: runState,
    created_at: "2026-10-22T10:00:00Z",
    failure_reason: "",
  };
  const handler = (input: RequestInfo, init?: RequestInit): Response => {
    const url = String(input);
    calls.push({ method: init?.method ?? "GET", url });
    if (url.endsWith("/tasks/t-1") && url.includes("/runs")) return json({ items: [run] });
    if (url.endsWith("/tasks/t-1")) return json(task);
    if (url.includes("?dry_run=true")) return json({ dry_run: true, counts: { runs: 1 }, run_ids: ["r-1"], working_roots: [] });
    if ((init?.method ?? "GET") === "DELETE") return json({ dry_run: false, counts: { runs: 1 }, run_ids: ["r-1"], working_roots_removed: 1 });
    if (url.includes("/cancel")) return json({ state: "cancelled", accepted: true });
    if (url.endsWith("/api/console/instances")) return json({ items: [], ui: { refresh_interval_ms: 5000 } });
    return json({});
  };
  globalThis.fetch = ((
    input: RequestInfo,
    init?: RequestInit
  ) => Promise.resolve(handler(input, init))) as typeof fetch;
  return { calls };
}

function renderPage(role: "operator" | "viewer", retry = 0) {
  return render(
    <AuthProvider initial={{ token: "tok", subject: "op", role }}>
      <TaskPage instanceID="eucent" taskID="t-1" initialRetry={retry} />
    </AuthProvider>
  );
}

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("TaskPage delete buttons", () => {
  it("offers delete task and delete run for operators in any state", async () => {
    mockAPI("running", "running");
    renderPage("operator");
    expect(await screen.findByTitle(/Delete the task/)).toBeInTheDocument();
    expect(screen.getByTitle(/Delete the current run/)).toBeInTheDocument();
  });

  it("hidden for viewers", async () => {
    mockAPI("failed", "failed");
    renderPage("viewer");
    // wait for render
    await screen.findByText("t-1");
    expect(screen.queryByTitle(/Delete the task/)).not.toBeInTheDocument();
  });

  it("run delete opens the dialog, confirms, refreshes and clears selection", async () => {
    const { calls } = mockAPI("failed", "failed");
    renderPage("operator");
    fireEvent.click(await screen.findByTitle(/Delete the current run/));
    await waitFor(() => expect(document.querySelector(".delete-report")?.textContent).toContain("runs:"));
    expect(calls.some((c) => c.method === "DELETE" && c.url.includes("/tasks/t-1/runs/0?dry_run=true"))).toBe(true);
    fireEvent.click(screen.getByText("Delete", { selector: "button" }));
    await waitFor(() =>
      expect(calls.some((c) => c.method === "DELETE" && c.url.includes("/tasks/t-1/runs/0") && !c.url.includes("dry_run"))).toBe(true)
    );
    // stays on the task page (no hash change to station)
    expect(location.hash).not.toContain("scecli");
  });

  it("task delete navigates to the station page on success", async () => {
    const originalHash = location.hash;
    mockAPI("failed", "failed");
    renderPage("operator");
    fireEvent.click(await screen.findByTitle(/Delete the task/));
    await waitFor(() => expect(document.querySelector(".delete-report")?.textContent).toContain("runs:"));
    fireEvent.click(screen.getByText("Delete", { selector: "button" }));
    await waitFor(() => expect(location.hash).toContain("/stations/scecli"));
    location.hash = originalHash;
  });
});
