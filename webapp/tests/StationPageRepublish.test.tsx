import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/preact";
import { StationPage } from "../src/pages/StationPage";
import { AuthProvider } from "../src/state/auth";
import type { StationRun } from "../src/api/types";

const runs: StationRun[] = [
  {
    run_id: "r-1", run_ref: "t-1/r0", task_id: "t-1", station_id: "scecli",
    state: "running", retry_index: 0, created_at: "2026-10-22T10:00:00Z",
  },
  {
    run_id: "r-2", run_ref: "t-2/r0", task_id: "t-2", station_id: "scecli",
    state: "complete", retry_index: 0, created_at: "2026-10-22T11:00:00Z",
  },
  {
    run_id: "r-3", run_ref: "t-3/r1", task_id: "t-3", station_id: "scecli",
    state: "failed", retry_index: 1, created_at: "2026-10-22T12:00:00Z",
  },
];

function response(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function mockAPI(opts?: { rejectFailedRun?: boolean }) {
  const calls: { method: string; url: string; body?: any }[] = [];
  const handler = (input: RequestInfo, init?: RequestInit): Response => {
    const url = String(input);
    const method = init?.method ?? "GET";
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, url, body });
    if (url.endsWith("/api/console/instances")) {
      return response({ items: [], ui: { refresh_interval_ms: 5000 } });
    }
    if (url.endsWith("/api/console/instances/eucent/stations")) {
      return response({ items: [{ station_id: "scecli", paused: false }] });
    }
    if (url.includes("/api/console/instances/eucent/runs")) {
      return response({
        items: runs,
        page_size: 50,
        ordering: "",
        filters: {},
        next_cursor: "",
        task_only: [],
        paused: false,
      });
    }
    if (url.endsWith("/tasks/t-2/runs/0/republish") && method === "POST") {
      return response({
        run_id: "r-2",
        task_id: "t-2",
        state: "finalizing",
        finalization_stage: "publication",
        accepted: true,
        publications: [{ publication_id: "p-2", state: "pending" }],
      }, 202);
    }
    if (url.endsWith("/tasks/t-3/runs/1/republish") && method === "POST") {
      if (opts?.rejectFailedRun) {
        return response(
          { error: { message: "run has no validated outputs to republish" } },
          409
        );
      }
      return response({
        run_id: "r-3",
        task_id: "t-3",
        state: "finalizing",
        finalization_stage: "publication",
        accepted: true,
        publications: [{ publication_id: "p-3", state: "pending" }],
      }, 202);
    }
    return response({});
  };
  globalThis.fetch = ((input: RequestInfo, init?: RequestInit) =>
    Promise.resolve(handler(input, init))) as typeof fetch;
  return { calls };
}

function renderPage(role: "operator" | "viewer") {
  return render(
    <AuthProvider initial={{ token: "tok", subject: "op", role }}>
      <StationPage instanceID="eucent" stationID="scecli" />
    </AuthProvider>
  );
}

async function selectAllAndOpen() {
  await screen.findByText("t-2/r0");
  fireEvent.click(screen.getByText("Select"));
  fireEvent.click(screen.getByLabelText("select all runs on this page"));
  const action = screen.getByText(/repeat publish selected/).closest("button")!;
  await waitFor(() => {
    expect(action.disabled).toBe(false);
    expect(action.textContent).toContain("(2)");
  });
  fireEvent.click(action);
  return screen.findByRole("dialog", { name: "Repeat publish selected runs" });
}

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("StationPage group repeat publish", () => {
  it("queues every eligible selected run with defaults and no publication IDs", async () => {
    const { calls } = mockAPI();
    renderPage("operator");
    const dialog = await selectAllAndOpen();

    expect(within(dialog).getByText(/state running is not eligible/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByText("Queue repeat publish (2)", { selector: "button" }));

    await waitFor(() => {
      const posts = calls.filter((c) => c.method === "POST" && c.url.endsWith("/republish"));
      expect(posts).toHaveLength(2);
    });
    const posts = calls.filter((c) => c.method === "POST" && c.url.endsWith("/republish"));
    const urls = posts.map((c) => c.url).sort();
    expect(urls[0]).toContain("/tasks/t-2/runs/0/republish");
    expect(urls[1]).toContain("/tasks/t-3/runs/1/republish");
    for (const post of posts) {
      expect(post.body.on_existing).toBe("verify");
      expect("publication_ids" in post.body).toBe(false);
      expect("force" in post.body).toBe(false);
    }
    expect(await within(dialog).findAllByText(/1 publication queued/)).toHaveLength(2);
  });

  it("requires skip acknowledgement and force overwrite with a reason", async () => {
    const { calls } = mockAPI();
    renderPage("operator");
    const dialog = await selectAllAndOpen();

    fireEvent.change(within(dialog).getByLabelText("Existing target policy"), {
      target: { value: "skip" },
    });
    fireEvent.click(within(dialog).getByText("Queue repeat publish (2)", { selector: "button" }));
    expect(await within(dialog).findByText(/Acknowledge that existing targets/)).toBeInTheDocument();
    expect(calls.some((c) => c.url.endsWith("/republish"))).toBe(false);

    fireEvent.click(
      within(dialog).getByLabelText(/I understand that existing targets are preserved/)
    );
    fireEvent.click(within(dialog).getByLabelText(/Force overwrite/));
    fireEvent.click(within(dialog).getByText("Queue repeat publish (2)", { selector: "button" }));
    expect(await within(dialog).findByText(/Force requires the overwrite policy/)).toBeInTheDocument();
    expect(calls.some((c) => c.url.endsWith("/republish"))).toBe(false);

    fireEvent.change(within(dialog).getByLabelText("Existing target policy"), {
      target: { value: "overwrite" },
    });
    fireEvent.click(within(dialog).getByText("Queue repeat publish (2)", { selector: "button" }));
    expect(await within(dialog).findByText(/Force requires a reason/)).toBeInTheDocument();
    expect(calls.some((c) => c.url.endsWith("/republish"))).toBe(false);
  });

  it("keeps per-run failures visible after partial acceptance", async () => {
    const { calls } = mockAPI({ rejectFailedRun: true });
    renderPage("operator");
    const dialog = await selectAllAndOpen();
    fireEvent.click(within(dialog).getByText("Queue repeat publish (2)", { selector: "button" }));

    await waitFor(() => {
      const posts = calls.filter((c) => c.method === "POST" && c.url.endsWith("/republish"));
      expect(posts).toHaveLength(2);
    });
    expect(await within(dialog).findByText(/1 publication queued/)).toBeInTheDocument();
    expect(
      await within(dialog).findByText(/run has no validated outputs to republish/)
    ).toBeInTheDocument();
    expect(within(dialog).getByText("Close", { selector: "button" })).toBeInTheDocument();
  });

  it("is not exposed to viewers", async () => {
    mockAPI();
    renderPage("viewer");
    await screen.findByText("t-1/r0");
    expect(screen.queryByText("Select")).not.toBeInTheDocument();
    expect(screen.queryByText(/repeat publish selected/)).not.toBeInTheDocument();
  });
});