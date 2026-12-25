import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor, cleanup, within } from "@testing-library/preact";
import { StationPage } from "../src/pages/StationPage";
import { AuthProvider } from "../src/state/auth";
import type { StationListItem, StationRun, TaskOnlyActivity } from "../src/api/types";
import type { StationSelection } from "../src/state/router";

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

const defaultStations: StationListItem[] = [
  { station_id: "watch", station_name: "Watch", paused: true },
  { station_id: "s_ndv", station_name: "NDVI", paused: false },
  { station_id: "s_camsp", station_name: "CAMSP", paused: false },
];

function runFor(stationID: string): StationRun {
  return {
    run_id: `run-${stationID}`,
    run_ref: `${stationID}-task/r0`,
    task_id: `${stationID}-task`,
    station_id: stationID,
    state: "complete",
    retry_index: 0,
    created_at: "2026-10-22T10:00:00Z",
    elapsed_time: "1m",
    working_root: `/wr/${stationID}`,
  };
}

interface MockCfg {
  stations?: StationListItem[];
  runs?: Record<string, StationRun[]>;
  taskOnly?: TaskOnlyActivity[];
  nextCursor?: string;
}

interface MockCall {
  method: string;
  url: string;
}

function installFetch(cfg: MockCfg = {}) {
  const stations = cfg.stations ?? defaultStations;
  const runs = cfg.runs ?? Object.fromEntries(stations.map((s) => [s.station_id, [runFor(s.station_id)]]));
  const calls: MockCall[] = [];
  const handler = (input: RequestInfo, init?: RequestInit): Response => {
    const url = String(input);
    const method = init?.method ?? "GET";
    calls.push({ method, url });
    const u = new URL(url, "http://console");
    if (u.pathname === "/api/console/instances") {
      return json({ items: [], ui: { refresh_interval_ms: 5000 } });
    }
    if (u.pathname === "/api/console/instances/eucent/stations") {
      return json({ items: stations });
    }
    if (u.pathname === "/api/console/instances/eucent/runs") {
      const ids = u.searchParams.getAll("station_id");
      const items = ids.flatMap((id) => runs[id] ?? []);
      const taskOnly = (cfg.taskOnly ?? []).filter(
        (task) => !task.station_id || ids.includes(task.station_id)
      );
      const paused =
        ids.length === 1
          ? stations.find((station) => station.station_id === ids[0])?.paused ?? false
          : undefined;
      return json({
        items,
        page_size: 50,
        ordering: "",
        filters: {},
        next_cursor: u.searchParams.get("cursor") ? "" : cfg.nextCursor ?? "",
        task_only: taskOnly,
        paused,
      });
    }
    if (u.pathname.endsWith("/config")) {
      const stationID = decodeURIComponent(u.pathname.split("/").slice(-2)[0]);
      return json({
        station_id: stationID,
        content_hash: "sha256:cfg",
        config_yaml: `station_id: ${stationID}\n`,
      });
    }
    return json({});
  };
  globalThis.fetch = ((input: RequestInfo, init?: RequestInit) =>
    Promise.resolve(handler(input, init))) as typeof fetch;
  return { calls };
}

function runsCalls(calls: MockCall[]): URL[] {
  return calls
    .filter((call) => call.url.includes("/api/console/instances/eucent/runs"))
    .map((call) => new URL(call.url, "http://console"));
}

function lastRunQuery(calls: MockCall[]): URL {
  const list = runsCalls(calls);
  return list[list.length - 1];
}

function renderPage(
  role: "operator" | "viewer",
  props: { stationID?: string; selection?: StationSelection } = {}
) {
  return render(
    <AuthProvider initial={{ token: "tok", subject: "op", role }}>
      <StationPage instanceID="eucent" {...props} />
    </AuthProvider>
  );
}

function triggerButton(): HTMLButtonElement {
  return document.querySelector(".station-filter-trigger") as HTMLButtonElement;
}

function triggerSummary(): string {
  return document.querySelector(".station-filter-summary")?.textContent ?? "";
}

function pauseButton(): HTMLButtonElement {
  const button = screen
    .getByText(/^(▶ Resume|⏸ Pause|Pause \/ Resume)$/)
    .closest("button");
  if (!button) throw new Error("pause button not found");
  return button;
}

function configButton(): HTMLButtonElement {
  const button = screen.getByText("Config").closest("button");
  if (!button) throw new Error("config button not found");
  return button;
}

beforeEach(() => {
  vi.restoreAllMocks();
  location.hash = "";
});

afterEach(() => {
  cleanup();
  location.hash = "";
});

describe("StationPage station filter", () => {
  it("shows single-station title and supports explicit subset, select all, unselect all", async () => {
    const { calls } = installFetch();
    renderPage("operator", { stationID: "watch" });

    await screen.findByText("watch-task/r0");
    expect(triggerSummary()).toBe("watch");
    expect(document.querySelector(".station-state-badge")?.textContent).toBe("paused");
    expect(pauseButton().textContent).toContain("Resume");
    expect(configButton().disabled).toBe(false);
    const initialQuery = new URL(runsCalls(calls)[0].toString());
    expect(initialQuery.searchParams.getAll("station_id")).toEqual(["watch"]);
    expect(initialQuery.searchParams.get("sort")).toBe("created_at");
    expect(initialQuery.searchParams.get("order")).toBe("DESC");
    expect(screen.getByRole("columnheader", { name: /Created/ }).textContent).toContain("▼");

    fireEvent.click(triggerButton());
    expect(screen.getByText("Select all")).toBeInTheDocument();
    expect(screen.getByText("Unselect all")).toBeInTheDocument();
    expect((screen.getByRole("checkbox", { name: "station watch" }) as HTMLInputElement).checked).toBe(true);
    expect((screen.getByRole("checkbox", { name: "station s_ndv" }) as HTMLInputElement).checked).toBe(false);
    expect(document.querySelector(".station-filter-paused")?.textContent).toBe("paused");

    fireEvent.click(screen.getByRole("checkbox", { name: "station s_ndv" }));
    await waitFor(() => expect(triggerSummary()).toBe("watch + s_ndv"));
    expect(screen.getByText("Select all")).toBeInTheDocument(); // stays open while toggling
    await waitFor(() => {
      const ids = lastRunQuery(calls).searchParams.getAll("station_id");
      expect(ids).toEqual(["watch", "s_ndv"]);
    });
    expect(location.hash).toBe("#/instances/eucent/stations?stations=watch&stations=s_ndv");
    expect(pauseButton().disabled).toBe(true);
    expect(pauseButton().textContent).toBe("Pause / Resume");
    expect(configButton().disabled).toBe(true);
    expect(document.querySelector(".station-state-badge")).toBeNull();

    fireEvent.click(screen.getByText("Select all"));
    await waitFor(() => expect(triggerSummary()).toBe("all stations"));
    for (const station of defaultStations) {
      expect((screen.getByRole("checkbox", { name: `station ${station.station_id}` }) as HTMLInputElement).checked).toBe(true);
    }
    await waitFor(() => {
      const ids = lastRunQuery(calls).searchParams.getAll("station_id").sort();
      expect(ids).toEqual(["s_camsp", "s_ndv", "watch"]);
    });
    expect(location.hash).toBe("#/instances/eucent/stations?mode=all");

    const beforeUnselect = runsCalls(calls).length;
    fireEvent.click(screen.getByText("Unselect all"));
    await waitFor(() => expect(triggerSummary()).toBe("no stations"));
    expect(screen.getByText(/No stations selected/)).toBeInTheDocument();
    expect(document.querySelector(".station-pagination")).toBeNull();
    expect(document.querySelector(".station-table")).toBeNull();
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(runsCalls(calls).length).toBe(beforeUnselect);
    expect(location.hash).toBe("#/instances/eucent/stations?mode=none");

    fireEvent.click(screen.getByRole("checkbox", { name: "station s_camsp" }));
    await waitFor(() => expect(triggerSummary()).toBe("s_camsp"));
    await screen.findByText("s_camsp-task/r0");
    expect(lastRunQuery(calls).searchParams.getAll("station_id")).toEqual(["s_camsp"]);
    expect(location.hash).toBe("#/instances/eucent/stations/s_camsp");

    fireEvent.click(screen.getByRole("checkbox", { name: "station s_camsp" }));
    await waitFor(() => expect(triggerSummary()).toBe("no stations"));
    expect(screen.getByText(/No stations selected/)).toBeInTheDocument();
  });

  it("defaults to Created descending on first open and toggles column sorts", async () => {
    const { calls } = installFetch();
    renderPage("operator", { stationID: "watch" });
    await screen.findByText("watch-task/r0");

    let query = lastRunQuery(calls);
    expect(query.searchParams.get("sort")).toBe("created_at");
    expect(query.searchParams.get("order")).toBe("DESC");
    expect(screen.getByRole("columnheader", { name: /Created/ }).className).toBe("sort-active");
    expect(screen.getByRole("columnheader", { name: /Created/ }).textContent).toContain("▼");

    fireEvent.click(screen.getByRole("columnheader", { name: /Created/ }));
    await waitFor(() => {
      query = lastRunQuery(calls);
      expect(query.searchParams.get("sort")).toBe("created_at");
      expect(query.searchParams.get("order")).toBe("ASC");
    });

    fireEvent.click(screen.getByRole("columnheader", { name: /Status/ }));
    await waitFor(() => {
      query = lastRunQuery(calls);
      expect(query.searchParams.get("sort")).toBe("run_id");
      expect(query.searchParams.get("order")).toBe("DESC");
    });
  });

  it("truncates long summaries and resets cursor and run selection on filter changes", async () => {
    const stations: StationListItem[] = ["a", "b", "c", "d", "e"].map((id) => ({
      station_id: id,
      paused: false,
    }));
    const { calls } = installFetch({ stations, nextCursor: "page-2" });
    renderPage("operator", { stationID: "a" });

    await screen.findByText("a-task/r0");
    fireEvent.click(screen.getByText("Next →"));
    await waitFor(() => expect(lastRunQuery(calls).searchParams.get("cursor")).toBe("page-2"));

    fireEvent.click(screen.getByText("Select"));
    fireEvent.click(await screen.findByLabelText("select a-task/r0"));
    expect(screen.getByText(/delete selected/).textContent).toContain("(1)");

    fireEvent.click(triggerButton());
    fireEvent.click(screen.getByText("Select all"));
    await waitFor(() => expect(triggerSummary()).toBe("all stations"));
    await waitFor(() => {
      const query = lastRunQuery(calls);
      expect(query.searchParams.get("cursor")).toBeNull();
      expect(query.searchParams.getAll("station_id").sort()).toEqual(["a", "b", "c", "d", "e"]);
    });
    expect((screen.getByLabelText("select a-task/r0") as HTMLInputElement).checked).toBe(false);
    expect(screen.getByText(/delete selected/).textContent).toContain("(0)");

    fireEvent.click(screen.getByRole("checkbox", { name: "station e" }));
    await waitFor(() => expect(triggerSummary()).toBe("a + b + c + 1 more"));

    // Sorting and pagination apply across the multi-station selection.
    fireEvent.click(screen.getByRole("columnheader", { name: /Created/ }));
    await waitFor(() => {
      const query = lastRunQuery(calls);
      expect(query.searchParams.get("sort")).toBe("created_at");
      expect(query.searchParams.get("order")).toBe("ASC");
      expect(query.searchParams.getAll("station_id").sort()).toEqual(["a", "b", "c", "d"]);
    });
    fireEvent.click(screen.getByText("Next →"));
    await waitFor(() => {
      const query = lastRunQuery(calls);
      expect(query.searchParams.get("cursor")).toBe("page-2");
      expect(query.searchParams.getAll("station_id").sort()).toEqual(["a", "b", "c", "d"]);
    });
    expect(screen.queryByRole("columnheader", { name: "Station" })).toBeNull();
  });

  it("disables per-station controls for multi selection and targets the effective single station", async () => {
    const { calls } = installFetch();
    renderPage("operator", { selection: { mode: "stations", stationIDs: ["watch", "s_ndv"] } });

    await screen.findByText("watch-task/r0");
    expect(configButton().disabled).toBe(true);
    expect(configButton().title).toContain("single station");
    expect(pauseButton().disabled).toBe(true);
    expect(pauseButton().textContent).toBe("Pause / Resume");
    expect(pauseButton().title).toContain("single station");
    expect(document.querySelector(".station-state-badge")).toBeNull();
    expect(screen.queryByRole("columnheader", { name: "Station" })).toBeNull();

    // Run select mode and batch actions remain available across stations.
    fireEvent.click(screen.getByText("Select"));
    expect(screen.getByLabelText("select all runs on this page")).toBeInTheDocument();
    expect(screen.getByText(/delete selected/)).toBeInTheDocument();

    fireEvent.click(triggerButton());
    fireEvent.click(screen.getByText("Unselect all"));
    fireEvent.click(screen.getByRole("checkbox", { name: "station s_ndv" }));
    await waitFor(() => expect(triggerSummary()).toBe("s_ndv"));
    expect(configButton().disabled).toBe(false);
    expect(pauseButton().disabled).toBe(false);
    expect(pauseButton().textContent).toContain("Pause");

    fireEvent.click(configButton());
    await screen.findByText("Station Config — s_ndv");
    expect(calls.some((call) => call.url.endsWith("/stations/s_ndv/config"))).toBe(true);
  });

  it("enables controls when all-stations resolves to a single configured station", async () => {
    installFetch({ stations: [{ station_id: "only", station_name: "Only", paused: true }] });
    renderPage("operator", { selection: { mode: "all" } });

    await screen.findByText("only-task/r0");
    expect(triggerSummary()).toBe("all stations");
    expect(configButton().disabled).toBe(false);
    expect(pauseButton().disabled).toBe(false);
    expect(pauseButton().textContent).toContain("Resume");
    expect(document.querySelector(".station-state-badge")?.textContent).toBe("paused");
  });

  it("shows multi-station task-only rows with destination paused state and suppresses them for no stations", async () => {
    const stations: StationListItem[] = [
      { station_id: "a", paused: true },
      { station_id: "b", paused: false },
    ];
    const taskOnly: TaskOnlyActivity[] = [
      {
        task_id: "a-held",
        station_id: "a",
        state: "accepted",
        created_at: "2026-10-22T09:00:00Z",
      },
      {
        task_id: "b-held",
        station_id: "b",
        state: "accepted",
        created_at: "2026-10-22T09:05:00Z",
      },
      {
        task_id: "a-failed",
        station_id: "a",
        state: "failed",
        created_at: "2026-10-22T09:10:00Z",
        failure_summary: "missing input a",
      },
    ];
    const { calls } = installFetch({ stations, taskOnly });
    renderPage("operator", { selection: { mode: "stations", stationIDs: ["a", "b"] } });

    const heldA = await waitFor(() => {
      const row = document.querySelector('tr[data-task-id="a-held"]');
      if (!row) throw new Error("a-held not rendered");
      return row as HTMLElement;
    });
    const heldB = document.querySelector('tr[data-task-id="b-held"]') as HTMLElement;
    const failedA = document.querySelector('tr[data-task-id="a-failed"]') as HTMLElement;
    expect(heldA.querySelector(".task-only-detail")?.textContent).toContain(
      "Station paused — accepted task is held"
    );
    expect(heldB.querySelector(".task-only-detail")?.textContent).toContain(
      "Accepted and waiting for admission"
    );
    expect(heldB.querySelector(".task-only-detail")?.textContent).not.toContain("Station paused");
    expect(failedA.querySelector(".task-only-detail")?.textContent).toContain("missing input a");
    expect(screen.queryByRole("columnheader", { name: "Station" })).toBeNull();
    expect(screen.getByText("a-task/r0")).toBeInTheDocument();
    expect(screen.getByText("b-task/r0")).toBeInTheDocument();

    const beforeUnselect = runsCalls(calls).length;
    fireEvent.click(triggerButton());
    fireEvent.click(screen.getByText("Unselect all"));
    await waitFor(() => expect(triggerSummary()).toBe("no stations"));
    expect(screen.queryByTestId("task-only-queued")).toBeNull();
    expect(screen.queryByTestId("task-only-failed")).toBeNull();
    expect(screen.getByText(/No stations selected/)).toBeInTheDocument();
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(runsCalls(calls).length).toBe(beforeUnselect);
  });
});
