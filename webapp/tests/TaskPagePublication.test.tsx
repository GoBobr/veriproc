import { describe, it, expect, beforeEach, vi } from "vitest";
import { readFileSync } from "node:fs";
import { render, screen, fireEvent, waitFor } from "@testing-library/preact";
import { TaskPage } from "../src/pages/TaskPage";
import { AuthProvider } from "../src/state/auth";

const styles = readFileSync("src/styles.css", "utf8");

type Pub = {
  publication_id: string;
  publication_state: string;
  on_existing: string;
  verification_outcome?: string;
  attempt_count?: number;
  archive_id: string;
  target_path: string;
};

function response(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function mockAPI(opts?: { canPublish?: boolean; role?: string }) {
  const canPublish = opts?.canPublish ?? true;
  const calls: { method: string; url: string; body?: any }[] = [];
  let publications: Pub[] = [
    {
      publication_id: "P1",
      publication_state: "failed",
      on_existing: "verify",
      verification_outcome: "unverified",
      attempt_count: 1,
      archive_id: "hot",
      target_path: "results/out.nc",
    },
  ];
  let finishPublication = false;
  const artifactBody = () => {
    const shown = canPublish
      ? publications.map((p) => finishPublication
          ? {
              ...p,
              publication_state: "published",
              verification_outcome: p.on_existing === "skip" ? "skipped_existing" : "verified",
            }
          : p)
      : [];
    return {
      items: [
        {
          artifact_id: "A1",
          logical_type: "output",
          publication_summary: {
            publications: shown,
            published_count: shown.filter((p) => p.publication_state === "published").length,
            pending_count: shown.filter((p) => p.publication_state === "pending").length,
            failed_count: shown.filter((p) => p.publication_state === "failed").length,
          },
        },
      ],
    };
  };
  const handler = (input: RequestInfo, init?: RequestInit): Response => {
    const url = String(input);
    const method = init?.method ?? "GET";
    let body: any;
    if (init?.body) body = JSON.parse(String(init.body));
    calls.push({ method, url, body });
    if (url.endsWith("/tasks/t-1") && !url.includes("/runs")) {
      return response({ task_id: "t-1", station_id: "s1", state: "complete" });
    }
    if (url.endsWith("/tasks/t-1/runs")) {
      return response({
        items: [{ run_id: "r-1", task_id: "t-1", retry_index: 0, state: "complete", created_at: "2026-10-22T10:00:00Z" }],
      });
    }
    if (url.endsWith("/runs/0/artifacts")) return response(artifactBody());
    if (url.endsWith("/runs/0/republish") && method === "POST") {
      publications = publications.map((p) => ({
        ...p,
        publication_state: "pending",
        on_existing: body.on_existing,
        verification_outcome: "",
        attempt_count: 2,
      }));
      return response(
        {
          run_id: "r-1",
          accepted: true,
          publications: body.publication_ids.map((id: string) => ({
            publication_id: id,
            state: "pending",
            on_existing: body.on_existing,
            attempt_count: 2,
          })),
        },
        202
      );
    }
    if (url.endsWith("/api/console/instances")) {
      return response({ items: [], ui: { refresh_interval_ms: 5000 } });
    }
    return response({});
  };
  globalThis.fetch = ((input: RequestInfo, init?: RequestInit) =>
    Promise.resolve(handler(input, init))) as typeof fetch;
  return {
    calls,
    finishPublication: () => {
      finishPublication = true;
    },
  };
}

function renderPage(role: "operator" | "viewer") {
  return render(
    <AuthProvider initial={{ token: "tok", subject: "op", role }}>
      <TaskPage instanceID="i1" taskID="t-1" initialRetry={0} />
    </AuthProvider>
  );
}

beforeEach(() => {
  vi.restoreAllMocks();
});

function mockPublicationFailedAPI() {
  const reason = "publication failed at verify for XTC: existing target cannot be verified";
  globalThis.fetch = ((input: RequestInfo) => {
    const url = String(input);
    let body: unknown = {};
    if (url.endsWith("/api/console/instances")) {
      body = { items: [], ui: { refresh_interval_ms: 5000 } };
    } else if (url.endsWith("/tasks/t-1") && !url.includes("/runs")) {
      body = { task_id: "t-1", station_id: "s1", state: "failed", failure_summary: reason };
    } else if (url.endsWith("/tasks/t-1/runs")) {
      body = {
        items: [{
          run_id: "r-1",
          task_id: "t-1",
          retry_index: 0,
          state: "failed",
          failure_stage: "publication",
          finalization_stage: "publication",
          failure_reason: reason,
          created_at: "2026-10-22T10:00:00Z",
        }],
      };
    } else if (url.endsWith("/runs/0/artifacts")) {
      body = { items: [] };
    }
    return Promise.resolve(response(body));
  }) as typeof fetch;
}

describe("TaskPage repeat publication", () => {
  it("does not offer execution retry for a publication-failed run", async () => {
    mockPublicationFailedAPI();
    renderPage("operator");
    await screen.findByText("t-1");
    await screen.findByText(/publication failed at verify/);
    expect(screen.queryByText("restart")).not.toBeInTheDocument();
    expect(document.querySelector(".run-failure-reason")?.textContent).toContain("failed");
  });

  it("is operator-only and derived from output publications", async () => {
    mockAPI({ canPublish: true });
    renderPage("operator");
    expect(await screen.findByText("repeat publication")).toBeInTheDocument();
  });

  it("is hidden from viewers", async () => {
    mockAPI();
    renderPage("viewer");
    await screen.findByText("t-1");
    await waitFor(() =>
      expect(screen.queryByText("repeat publication")).not.toBeInTheDocument()
    );
  });

  it("keeps publication rows in separate grid columns", async () => {
    const style = document.createElement("style");
    style.textContent = styles;
    document.head.appendChild(style);
    try {
      mockAPI({ canPublish: true });
      renderPage("operator");
      fireEvent.click(await screen.findByText("repeat publication"));
      const row = (await screen.findByText("P1")).closest(".publication-row");
      expect(row).not.toBeNull();
      // .dialog label must not override the specialized publication-row grid.
      expect(window.getComputedStyle(row as Element).display).toBe("grid");
      expect(window.getComputedStyle(row as Element).marginTop).toBe("0px");
    } finally {
      style.remove();
    }
  });

  it("queues skip with an explicit acknowledgement and renders skipped_existing", async () => {
    const api = mockAPI();
    const { calls } = api;
    renderPage("operator");
    fireEvent.click(await screen.findByText("repeat publication"));

    const policy = await screen.findByLabelText("Existing target policy");
    fireEvent.change(policy, { target: { value: "skip" } });
    fireEvent.click(screen.getByText("Queue publication", { selector: "button" }));
    expect(await screen.findByText(/Acknowledge that the existing target is preserved/)).toBeInTheDocument();
    expect(calls.some((c) => c.url.endsWith("/republish"))).toBe(false);

    fireEvent.click(screen.getByLabelText(/I understand that an existing target is preserved/));
    fireEvent.click(screen.getByText("Queue publication", { selector: "button" }));

    await waitFor(() => expect(screen.getByText(/Publication queued/)).toBeInTheDocument());
    const post = calls.find((c) => c.url.endsWith("/republish"));
    expect(post?.body.on_existing).toBe("skip");
    expect(post?.body.publication_ids).toEqual(["P1"]);
    expect(screen.getByText(/pending/)).toBeInTheDocument();
    api.finishPublication();
    await waitFor(
      () => expect(screen.getByText(/skipped_existing/)).toBeInTheDocument(),
      { timeout: 3500 }
    );
  });

  it("requires force reason and overwrite for force", async () => {
    const { calls } = mockAPI();
    renderPage("operator");
    fireEvent.click(await screen.findByText("repeat publication"));
    fireEvent.click(await screen.findByLabelText(/Force overwrite/));
    fireEvent.click(screen.getByText("Queue publication", { selector: "button" }));
    expect(await screen.findByText(/Force requires the overwrite policy/)).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Existing target policy"), {
      target: { value: "overwrite" },
    });
    fireEvent.click(screen.getByText("Queue publication", { selector: "button" }));
    expect(await screen.findByText(/Force requires a reason/)).toBeInTheDocument();
    expect(calls.some((c) => c.url.endsWith("/republish"))).toBe(false);

    fireEvent.input(screen.getByLabelText("Reason"), { target: { value: "stale target" } });
    fireEvent.click(screen.getByText("Queue publication", { selector: "button" }));
    await waitFor(() => expect(calls.some((c) => c.url.endsWith("/republish"))).toBe(true));
    const post = calls.find((c) => c.url.endsWith("/republish"));
    expect(post?.body.force).toBe(true);
    expect(post?.body.reason).toBe("stale target");
  });
});