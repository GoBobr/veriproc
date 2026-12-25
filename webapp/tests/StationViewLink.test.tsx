import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor, cleanup } from "@testing-library/preact";
import { AuthProvider } from "../src/state/auth";
import { App } from "../src/App";
import type { Identity } from "../src/api/types";

const UI = {
  refresh_interval_ms: 0,
  visible_slot_count: 12,
  completed_visibility_ms: 30000,
  default_stats_since_ms: 3600000,
  preview_max_bytes: 1024,
  card_min_width_px: 300,
  card_max_width_px: 600,
  station_runs_page_size: 50,
  page_title: "VeriProc Operator Console",
};

const VP1 = { id: "vp1", title: "VP One", base_url: "http://a", working_root_base: "/tmp" };

const viewerSession = { token: "tok", subject: "viewer", role: "viewer" as const };
const anonymousSession: Identity & { token: string } = {
  token: "",
  subject: "anonymous",
  role: "viewer",
  anonymous: true,
};

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

function installFetch() {
  const calls: string[] = [];
  const handler = (input: RequestInfo): Response => {
    const raw = String(input);
    calls.push(raw);
    const u = new URL(raw, "http://console");
    if (u.pathname === "/api/console/instances") {
      return json({ items: [VP1], ui: UI });
    }
    if (u.pathname === "/api/console/instances/vp1/dashboard") {
      return json({
        instance_id: "vp1",
        title: "VP One",
        status: "ok",
        since: "2026-05-27T12:00:00Z",
        stations: [
          {
            station_id: "STA",
            station_name: "Station A",
            paused: false,
            running_count: 0,
            queued_count: 0,
            counts: { success: 0, failure: 0 },
            slots: [],
            overflow: 0,
          },
        ],
        last_refresh: "2026-05-28T12:00:00Z",
      });
    }
    if (u.pathname === "/api/console/instances/vp1/stations") {
      return json({
        items: [
          { station_id: "STA", station_name: "Station A", paused: false },
          { station_id: "STB", station_name: "Station B", paused: true },
        ],
      });
    }
    if (u.pathname === "/api/console/instances/vp1/runs") {
      const ids = u.searchParams.getAll("station_id");
      return json({
        items: ids.map((id) => ({
          run_id: `run-${id}`,
          run_ref: `${id}-task/r0`,
          task_id: `${id}-task`,
          station_id: id,
          state: "complete",
          retry_index: 0,
          created_at: "2026-10-22T10:00:00Z",
        })),
        page_size: 50,
        ordering: "",
        filters: {},
        task_only: [],
        paused: ids.length === 1 ? ids[0] === "STB" : undefined,
      });
    }
    return json({});
  };
  globalThis.fetch = ((input: RequestInfo) => Promise.resolve(handler(input))) as typeof fetch;
  return { calls };
}

beforeEach(() => {
  vi.restoreAllMocks();
  location.hash = "";
});

afterEach(() => {
  cleanup();
  location.hash = "";
});

describe("instance card Station view link", () => {
  for (const [label, session] of [
    ["viewer", viewerSession],
    ["anonymous", anonymousSession],
  ] as const) {
    it(`is rendered in the instance header for ${label} sessions`, async () => {
      installFetch();
      render(
        <AuthProvider initial={session}>
          <App />
        </AuthProvider>
      );
      const link = await screen.findByText(/Station view/);
      expect(link.tagName).toBe("A");
      expect(link.getAttribute("href")).toBe("#/instances/vp1/stations?mode=all");
      expect(link.closest(".instance-header")).toBeTruthy();
      expect(link.parentElement?.classList.contains("instance-header-actions")).toBe(true);
    });
  }

  it("opens the all-stations station view in the same tab from the card link", async () => {
    const { calls } = installFetch();
    render(
      <AuthProvider initial={viewerSession}>
        <App />
      </AuthProvider>
    );
    const link = await screen.findByText(/Station view/);
    fireEvent.click(link);
    await waitFor(() =>
      expect(document.querySelector(".station-filter-summary")?.textContent).toBe("all stations")
    );
    expect(location.hash).toBe("#/instances/vp1/stations?mode=all");
    await screen.findByText("STA-task/r0");
    expect(screen.getByText("STB-task/r0")).toBeInTheDocument();
    const runCalls = calls.filter((url) => url.includes("/api/console/instances/vp1/runs"));
    const query = new URL(runCalls[runCalls.length - 1], "http://console");
    expect(query.searchParams.getAll("station_id").sort()).toEqual(["STA", "STB"]);
  });

  it("still opens a legacy single-station path as that selected station", async () => {
    installFetch();
    location.hash = "#/instances/vp1/stations/STA";
    render(
      <AuthProvider initial={viewerSession}>
        <App />
      </AuthProvider>
    );
    await screen.findByText("STA-task/r0");
    expect(document.querySelector(".station-filter-summary")?.textContent).toBe("STA");
  });
});
