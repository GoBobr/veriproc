import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/preact";
import { StationPage } from "../src/pages/StationPage";
import { AuthProvider } from "../src/state/auth";
import type { StationRun } from "../src/api/types";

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

function mockAPI() {
  const calls: { method: string; url: string; body?: unknown }[] = [];
  const handler = (input: RequestInfo, init?: RequestInit): Response => {
    const url = String(input);
    const method = init?.method ?? "GET";
    calls.push({
      method,
      url,
      body: init?.body ? JSON.parse(String(init.body)) : undefined,
    });
    if (url.includes("/stations/scecli/runs"))
      return json({ items: runs, page_size: 50, ordering: "", filters: {} });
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
    // change sort column (server-side re-fetch, same items)
    fireEvent.click(screen.getByText("Created"));
    await screen.findByText("t-1/r0");
    expect((screen.getByLabelText("select t-1/r0") as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText(/delete selected/).textContent).toContain("(1)");
  });
});
