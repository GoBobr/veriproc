import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/preact";
import { StationPage } from "../src/pages/StationPage";
import { AuthProvider } from "../src/state/auth";
import type { StationListItem, StationRun, TaskOnlyActivity } from "../src/api/types";

const runs: StationRun[] = [
  {
    run_id: "r-1", run_ref: "t-1/r0", task_id: "t-1", station_id: "scecli",
    state: "running", retry_index: 0, created_at: "2026-10-22T10:00:00Z",
    elapsed_time: "1m",
  },
  {
    run_id: "r-2", run_ref: "t-2/r0", task_id: "t-2", station_id: "scecli",
    state: "complete", retry_index: 0, created_at: "2026-10-22T11:00:00Z",
    elapsed_time: "2m",
  },
  {
    run_id: "r-3", run_ref: "t-3/r1", task_id: "t-3", station_id: "scecli",
    state: "failed", retry_index: 1, created_at: "2026-10-22T12:00:00Z",
    elapsed_time: "3m",
  },
];

const deleteReport = (dryRun: boolean) => ({
  dry_run: dryRun,
  counts: { runs: 1 },
  task_ids: null,
  run_ids: ["whatever"],
  working_roots: ["/wr/x"],
  working_roots_removed: dryRun ? 0 : 1,
  filesystem_errors: [],
});

const taskOnly: TaskOnlyActivity[] = [
  {
    task_id: "held-1",
    state: "accepted",
    created_at: "2026-10-22T09:00:00Z",
    start: "2026-10-22T08:00:00Z",
    end: "2026-10-22T08:03:00Z",
  },
  {
    task_id: "failed-no-run",
    state: "failed",
    created_at: "2026-10-22T09:05:00Z",
    failure_summary: "mandatory input SCE_2__CSM______ is missing",
  },
];

function mockAPI(opts?: {
  runs?: StationRun[];
  taskOnly?: TaskOnlyActivity[];
  paused?: boolean;
  nextCursor?: string;
  secondPageRuns?: StationRun[];
  stations?: StationListItem[];
}) {
  const calls: { method: string; url: string; body?: unknown }[] = [];
  const handler = (input: RequestInfo, init?: RequestInit): Response => {
    const url = String(input);
    const method = init?.method ?? "GET";
    calls.push({
      method,
      url,
      body: init?.body ? JSON.parse(String(init.body)) : undefined,
    });
    if (url.endsWith("/api/console/instances/eucent/stations")) {
      return json({
        items: opts?.stations ?? [
          { station_id: "scecli", station_name: "SCE CLI", paused: opts?.paused ?? false },
        ],
      });
    }
    if (url.includes("/api/console/instances/eucent/runs")) {
      const parsed = new URL(url, "http://console");
      const stationFilter = parsed.searchParams.getAll("station_id");
      const secondPage = parsed.searchParams.get("cursor") === "page-2";
      const pageRuns = (opts?.runs ?? runs).filter(
        (run) =>
          stationFilter.length === 0 ||
          !run.station_id ||
          stationFilter.includes(run.station_id)
      );
      return json({
        items: secondPage ? opts?.secondPageRuns ?? [] : pageRuns,
        page_size: 50,
        ordering: "",
        filters: {},
        next_cursor: secondPage ? "" : opts?.nextCursor ?? "",
        task_only: opts?.taskOnly ?? [],
        paused: stationFilter.length === 1 ? opts?.paused ?? false : undefined,
      });
    }
    if (url.includes("/tasks/held-1/retry") || url.includes("/tasks/failed-no-run/retry"))
      return json({ task_id: "retried", state: "accepted" });
    if (url.includes("/cancel")) return json({ state: "cancelled", accepted: true });
    if (method === "DELETE" && url.includes("?dry_run=true")) return json(deleteReport(true));
    if (method === "DELETE") return json(deleteReport(false));
    if (url.endsWith("/api/console/instances"))
      return json({ items: [], ui: { refresh_interval_ms: 5000 } });
    return json({});
  };
  globalThis.fetch = ((
    input: RequestInfo,
    init?: RequestInit
  ) => Promise.resolve(handler(input, init))) as typeof fetch;
  return { calls };
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

function renderPage(role: "operator" | "viewer") {
  return render(
    <AuthProvider initial={{ token: "tok", subject: "op", role }}>
      <StationPage instanceID="eucent" stationID="scecli" />
    </AuthProvider>
  );
}

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("StationPage row actions", () => {
  it("cancel is enabled for non-terminal and disabled for terminal runs, hitting the cancel API", async () => {
    const { calls } = mockAPI();
    renderPage("operator");
    const cancelBtns = await waitFor(() => {
      const btns = document.querySelectorAll(".row-cancel");
      expect(btns).toHaveLength(3);
      return [...btns] as HTMLButtonElement[];
    });
    expect(cancelBtns[0].disabled).toBe(false); // running
    expect(cancelBtns[1].disabled).toBe(true); // complete
    expect(cancelBtns[2].disabled).toBe(true); // failed
    fireEvent.click(cancelBtns[0]);
    await waitFor(() =>
      expect(calls.some((c) => c.method === "POST" && c.url.endsWith("/tasks/t-1/runs/0/cancel"))).toBe(true)
    );
  });

  it("trash opens the delete dialog and confirm deletes also for terminal runs", async () => {
    const { calls } = mockAPI();
    renderPage("operator");
    const trash = (await screen.findAllByTitle("delete this run"))[1]; // complete run
    fireEvent.click(trash);
    await waitFor(() => expect(document.querySelector(".delete-report")?.textContent).toContain("runs:"));
    expect(calls.some((c) => c.method === "DELETE" && c.url.includes("/tasks/t-2/runs/0?dry_run=true"))).toBe(true);
    fireEvent.click(screen.getByText("Delete", { selector: "button" }));
    await waitFor(() =>
      expect(calls.some((c) => c.method === "DELETE" && c.url.includes("/tasks/t-2/runs/0") && !c.url.includes("dry_run"))).toBe(true)
    );
  });

  it("viewers see no actions column", async () => {
    mockAPI();
    renderPage("viewer");
    await screen.findByText("t-1/r0");
    expect(document.querySelectorAll(".row-delete").length).toBe(0);
  });
});

describe("StationPage task-only activity", () => {
  it("shows held accepted and runless failed tasks above the run table", async () => {
    mockAPI({ runs: [], taskOnly, paused: true });
    renderPage("operator");

    await screen.findByText("held-1");
    expect(screen.getByText("Queued — no run yet")).toBeInTheDocument();
    expect(screen.getByText("Failed before run creation")).toBeInTheDocument();
    expect(screen.getByText("failed-no-run")).toBeInTheDocument();
    expect(screen.getByText(/mandatory input SCE_2__CSM______ is missing/)).toBeInTheDocument();
    expect(screen.getByText(/Station paused — accepted task is held/)).toBeInTheDocument();
    expect(screen.getByText("No runs on this page; task activity is shown above.")).toBeInTheDocument();
    expect(screen.queryByText("No runs or pending tasks found for this station.")).not.toBeInTheDocument();

    // No run-scoped action should be rendered for task-only records.
    expect(document.querySelector("[data-testid=task-only-queued] .row-cancel")).toBeNull();
    expect(document.querySelector("[data-testid=task-only-failed] .row-cancel")).toBeNull();
    expect(screen.getAllByTitle("open task without a run").length).toBeGreaterThan(0);
    const heldLink = screen.getByText("held-1").closest("a")!;
    expect(heldLink.getAttribute("href")).toBe("#/instances/eucent/tasks/held-1");
    expect(heldLink.getAttribute("href")).not.toContain("/runs/");
  });

  it("failed task-only retry uses the task endpoint and refreshes", async () => {
    const { calls } = mockAPI({ runs: [], taskOnly: [taskOnly[1]] });
    renderPage("operator");

    const retry = await screen.findByTitle("retry this task");
    fireEvent.click(retry);
    await waitFor(() =>
      expect(
        calls.some(
          (c) => c.method === "POST" && c.url.endsWith("/tasks/failed-no-run/retry")
        )
      ).toBe(true)
    );
    expect(calls.some((c) => c.url.includes("/runs/0/"))).toBe(false);
  });

  it("task-only delete uses task dry-run without a run path", async () => {
    const { calls } = mockAPI({ runs: [], taskOnly });
    renderPage("operator");

    const del = (await screen.findAllByTitle("delete this task"))[0];
    fireEvent.click(del);
    await waitFor(() =>
      expect(
        calls.some(
          (c) => c.method === "DELETE" && c.url.endsWith("/tasks/held-1?dry_run=true")
        )
      ).toBe(true)
    );
    expect(calls.some((c) => c.url.includes("/tasks/held-1/runs/"))).toBe(false);
  });

  it("task-only rows stay outside run select-all and batch operations", async () => {
    mockAPI({ runs, taskOnly });
    renderPage("operator");

    await screen.findByText("held-1");
    fireEvent.click(screen.getByText("Select"));
    fireEvent.click(screen.getByLabelText("select all runs on this page"));
    expect(screen.getByText(/delete selected/).textContent).toContain(`(${runs.length})`);
    expect(document.querySelectorAll("[data-testid^=task-only-] input[type=checkbox]").length).toBe(0);
  });

  it("keeps task-only sections visible on a later run page", async () => {
    const { calls } = mockAPI({
      runs: [runs[0]],
      secondPageRuns: [runs[1]],
      taskOnly,
      nextCursor: "page-2",
    });
    renderPage("operator");

    await screen.findByText("held-1");
    fireEvent.click(screen.getByText("Next →"));
    await waitFor(() =>
      expect(calls.some((c) => c.url.includes("cursor=page-2"))).toBe(true)
    );
    await screen.findByText("t-2/r0");
    expect(screen.getByText("held-1")).toBeInTheDocument();
    expect(screen.getByText("failed-no-run")).toBeInTheDocument();
    expect(screen.queryByText("t-1/r0")).not.toBeInTheDocument();
  });
});

describe("StationPage select mode", () => {
  it("toggle reveals checkbox column and batch buttons; select-all and cancel only selected", async () => {
    const { calls } = mockAPI();
    renderPage("operator");
    await screen.findByText("t-1/r0");
    fireEvent.click(screen.getByText("Select"));

    // select all, then uncheck the running one: only terminal runs stay
    fireEvent.click(screen.getByLabelText("select all runs on this page"));
    fireEvent.click(screen.getByLabelText("select t-1/r0"));

    // batch buttons show counts: cancel counts only the non-terminal selected
    expect(screen.getByText(/cancel selected/).textContent).toContain("(0)");
    expect(screen.getByText(/delete selected/).textContent).toContain("(2)");

    // cancel selected with no non-terminal selection issues no cancels
    fireEvent.click(screen.getByText(/cancel selected/));
    await new Promise((r) => setTimeout(r, 20));
    expect(calls.filter((c) => c.url.includes("/cancel")).length).toBe(0);

    // re-select the running one, then cancel selected
    fireEvent.click(screen.getByLabelText("select t-1/r0"));
    fireEvent.click(screen.getByText(/cancel selected/));
    await waitFor(() =>
      expect(calls.some((c) => c.method === "POST" && c.url.endsWith("/tasks/t-1/runs/0/cancel"))).toBe(true)
    );
  });

  it("delete selected deletes only selected rows", async () => {
    const { calls } = mockAPI();
    renderPage("operator");
    await screen.findByText("t-1/r0");
    fireEvent.click(screen.getByText("Select"));
    fireEvent.click(screen.getByLabelText("select t-1/r0"));
    fireEvent.click(screen.getByLabelText("select t-3/r1"));
    fireEvent.click(screen.getByText(/delete selected/).closest("button")!);

    await waitFor(() => expect(document.querySelector(".delete-report")?.textContent).toContain("runs: 2"));
    // both dry-run previews issued
    expect(calls.filter((c) => c.method === "DELETE" && c.url.includes("dry_run")).length).toBe(2);
    // aggregated preview merges two reports
    expect(document.querySelector(".delete-report")?.textContent).toContain("runs: 2"); // counts.runs summed

    fireEvent.click(screen.getByText("Delete", { selector: "button" }));
    await waitFor(() =>
      expect(calls.filter((c) => c.method === "DELETE" && !c.url.includes("dry_run")).length).toBe(2)
    );
  });

  it("checkbox selection persists across client-side sort change", async () => {
    mockAPI();
    renderPage("operator");
    await screen.findByText("t-1/r0");
    fireEvent.click(screen.getByText("Select"));
    fireEvent.click(screen.getByLabelText("select t-1/r0"));
    // change sort direction (server-side re-fetch, same items)
    fireEvent.click(screen.getByRole("columnheader", { name: /Created/ }));
    await screen.findByText("t-1/r0");
    expect((screen.getByLabelText("select t-1/r0") as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText(/delete selected/).textContent).toContain("(1)");
  });
});
