import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { useAuth } from "../state/auth";
import { useFetch, usePoll } from "../state/poll";
import { stationSelectionHref, taskHref, type StationSelection } from "../state/router";
import { StationConfigDialog } from "../components/StationConfigDialog";
import { BulkPublicationDialog } from "../components/BulkPublicationDialog";
import { DeleteDialog, type DeleteTarget } from "../components/DeleteDialog";
import type {
  StationListItem,
  StationRun,
  StationRunsResponse,
  TaskOnlyActivity,
} from "../api/types";

interface Props {
  instanceID: string;
  stationID?: string;
  selection?: StationSelection;
}

type SortCol = "run_id" | "created_at" | "task_id" | "elapsed";
type SortDir = "ASC" | "DESC";

const POLL_INTERVAL_MS = 5000;
const PAGE_SIZE_OPTIONS = [10, 25, 50, 100];

function selectionKey(selection: StationSelection): string {
  if (selection.mode === "all") return "all";
  if (selection.mode === "none") return "none";
  return "stations:" + selection.stationIDs.join("\u0000");
}

function initialSelection(stationID?: string, selection?: StationSelection): StationSelection {
  if (selection) return selection;
  if (stationID) return { mode: "stations", stationIDs: [stationID] };
  return { mode: "all" };
}

function sameStationSet(ids: string[], other: string[]): boolean {
  if (ids.length !== other.length) return false;
  const set = new Set(ids);
  return other.every((id) => set.has(id));
}

function selectionSummary(selection: StationSelection): string {
  if (selection.mode === "all") return "all stations";
  if (selection.mode === "none") return "no stations";
  const ids = selection.stationIDs;
  if (ids.length === 1) return ids[0];
  if (ids.length <= 3) return ids.join(" + ");
  return `${ids.slice(0, 3).join(" + ")} + ${ids.length - 3} more`;
}

function emptyRunsResponse(pageSize: number): StationRunsResponse {
  return {
    items: [],
    page_size: pageSize,
    ordering: "",
    filters: {},
    task_only: [],
  };
}

function resolveStationIDs(selection: StationSelection, stations: StationListItem[]): string[] {
  if (selection.mode === "none") return [];
  if (selection.mode === "all") return stations.map((station) => station.station_id);
  return selection.stationIDs;
}

// Map a run state to the dashboard slot kind for colour reuse.
function stateToKind(state: string): string {
  switch (state) {
    case "running":
      return "running";
    case "queued":
    case "pending":
      return "queued";
    case "complete":
      return "completed";
    case "failed":
      return "failed";
    case "cancelled":
      return "cancelled";
    case "finalizing":
      return "running";
    default:
      return "queued";
  }
}

// Format an ISO-8601 timestamp to millisecond precision.
function fmtTime(raw: unknown): string {
  if (!raw || raw === "—") return "—";
  const s = String(raw);
  return s.replace(/(\.(\d{3}))\d+(Z|[+-]\d{2}:\d{2})?$/, "$1$3");
}

// Parse an elapsed-time string (e.g. "5m30s", "1:23:45", "2-12:00:00")
// to seconds for sorting. Returns -1 for empty/unparseable values so
// they sort last in ascending order.
function elapsedToSeconds(s: string): number {
  if (!s) return -1;
  // Go duration format: "5m30s", "1h2m3s", etc.
  const goMatch = s.match(/^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+(?:\.\d+)?)s)?$/);
  if (goMatch && s.includes("s")) {
    const h = parseInt(goMatch[1] || "0", 10);
    const m = parseInt(goMatch[2] || "0", 10);
    const sec = parseFloat(goMatch[3] || "0");
    return h * 3600 + m * 60 + sec;
  }
  // sacct format: "[DD-]HH:MM:SS"
  const parts = s.split(/[-:]/).map(Number);
  if (parts.every((n) => !isNaN(n))) {
    let mult = 1;
    let total = 0;
    for (let i = parts.length - 1; i >= 0; i--) {
      total += parts[i] * mult;
      mult *= 60;
      if (mult > 3600) mult = 24; // days
    }
    return total;
  }
  return -1;
}

interface TaskOnlyTableProps {
  title: string;
  kind: "queued" | "failed";
  items: TaskOnlyActivity[];
  instanceID: string;
  paused?: boolean;
  stationPaused?: Map<string, boolean>;
  isOperator: boolean;
  onRetry: (taskID: string) => void;
  onDelete: (taskID: string) => void;
}

// TaskOnlyTable renders accepted/failed tasks that never created a run.
// These are deliberately not StationRun rows: they never participate in run
// sorting, pagination, selection, cancel, logs, or working-root actions.
function TaskOnlyTable({
  title,
  kind,
  items,
  instanceID,
  paused,
  stationPaused,
  isOperator,
  onRetry,
  onDelete,
}: TaskOnlyTableProps) {
  if (items.length === 0) return null;
  return (
    <section class={`task-only-section ${kind}`} data-testid={`task-only-${kind}`}>
      <h3>{title}</h3>
      <table class="station-table task-only-table">
        <thead>
          <tr>
            <th>Task ID</th>
            <th>State</th>
            <th>Created</th>
            <th>Window</th>
            <th>Details</th>
            <th>Actions</th>
          </tr>
        </thead>
        <tbody>
          {items.map((task) => {
            const pausedHere =
              paused !== undefined
                ? paused
                : task.station_id
                  ? stationPaused?.get(task.station_id)
                  : undefined;
            return (
              <tr key={task.task_id} data-task-id={task.task_id}>
                <td class="run-id-cell">
                  <a
                    href={taskHref(instanceID, task.task_id)}
                    target="_blank"
                    rel="noopener"
                    title="open task without a run"
                  >
                    {task.task_id}
                  </a>
                </td>
                <td>
                  <span class={`status-btn ${kind}`} data-kind={kind}>
                    {task.state}
                  </span>
                </td>
                <td class="mono">{fmtTime(task.created_at)}</td>
                <td class="mono">
                  {task.start || task.end
                    ? `${fmtTime(task.start)} → ${fmtTime(task.end)}`
                    : "—"}
                </td>
                <td class="task-only-detail">
                  {kind === "failed"
                    ? task.failure_summary || "Task failed before a run was created."
                    : pausedHere
                      ? "Station paused — accepted task is held before admission; no run yet."
                      : "Accepted and waiting for admission; no run has been created yet."}
                </td>
                <td class="actions-col">
                  <button
                    class="secondary small task-open"
                    title="open task without a run"
                    onClick={() =>
                      window.open(taskHref(instanceID, task.task_id), "_blank")
                    }
                  >
                    Open
                  </button>
                  {isOperator && kind === "failed" && (
                    <>
                      {" "}
                      <button
                        class="secondary small task-retry"
                        title="retry this task"
                        onClick={() => onRetry(task.task_id)}
                      >
                        Retry
                      </button>
                    </>
                  )}
                  {isOperator && (
                    <>
                      {" "}
                      <button
                        class="icon-btn task-delete"
                        title="delete this task"
                        onClick={() => onDelete(task.task_id)}
                      >
                        🗑
                      </button>
                    </>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </section>
  );
}

export function StationPage({ instanceID, stationID, selection }: Props) {
  const { client, session } = useAuth();
  const isOperator = session?.role === "operator";

  // Fetch instance list for UI config (page size default, refresh interval).
  const instancesQ = useFetch(() => client.instances(), []);
  const uiConfig = instancesQ.data?.ui;
  const defaultPageSize = uiConfig?.station_runs_page_size ?? 50;
  const refreshInterval = uiConfig?.refresh_interval_ms
    ? Math.max(uiConfig.refresh_interval_ms, 2000)
    : POLL_INTERVAL_MS;

  // Sorting + pagination state.
  const [sortCol, setSortCol] = useState<SortCol>("created_at");
  const [sortDir, setSortDir] = useState<SortDir>("DESC");
  const [pageSize, setPageSize] = useState(50);
  const [cursor, setCursor] = useState<string | null>(null);
  const [cursorStack, setCursorStack] = useState<(string | null)[]>([]);
  // Config-dialog visibility (read-only, available to viewers too).
  const [showConfig, setShowConfig] = useState(false);
  // Select mode + batch destructive actions (operators only, frontend-only
  // state — selection is scoped to the current page and persists across
  // client-side sorting).
  const [selectMode, setSelectMode] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [deleteTargets, setDeleteTargets] = useState<DeleteTarget[] | null>(null);
  const [bulkRepublishOpen, setBulkRepublishOpen] = useState(false);

  // Station list for the filter dropdown and per-station paused markers.
  const stationListQ = usePoll(
    () => client.stations(instanceID),
    refreshInterval,
    [instanceID, session?.token]
  );
  const stations = useMemo(
    () => stationListQ.data?.items ?? [],
    [stationListQ.data]
  );
  const stationsReady = stationListQ.data !== null || !!stationListQ.error;
  const stationPaused = useMemo(
    () => new Map(stations.map((station) => [station.station_id, station.paused])),
    [stations]
  );

  // Selection state mirrors the route-driven selection while remaining usable
  // for direct component renders. User changes update the URL hash; back/forward
  // route updates sync back into local state.
  const [selectionState, setSelectionState] = useState<StationSelection>(() =>
    initialSelection(stationID, selection)
  );
  const propSelectionKey = selection ? selectionKey(selection) : "";
  useEffect(() => {
    if (!selection) return;
    if (selectionKey(selection) === selectionKey(selectionState)) return;
    setSelectionState(selection);
    setCursor(null);
    setCursorStack([]);
    setSelected(new Set());
  }, [propSelectionKey]); // eslint-disable-line react-hooks/exhaustive-deps

  const [filterOpen, setFilterOpen] = useState(false);
  const filterRef = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    if (!filterOpen) return;
    const onDown = (e: MouseEvent) => {
      if (!filterRef.current?.contains(e.target as Node)) setFilterOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFilterOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [filterOpen]);

  // Sync page size once UI config is loaded.
  useEffect(() => {
    if (defaultPageSize > 0 && pageSize === 50 && defaultPageSize !== 50) {
      setPageSize(defaultPageSize);
    }
  }, [defaultPageSize]); // eslint-disable-line react-hooks/exhaustive-deps

  const resolvedStationIDs = useMemo(
    () => resolveStationIDs(selectionState, stations),
    [selectionState, stations]
  );
  const stationQueryKey = resolvedStationIDs.join("\u0000");
  const runsActive = resolvedStationIDs.length > 0;
  const allStationsLoading = selectionState.mode === "all" && !stationsReady;
  const singleStation =
    resolvedStationIDs.length === 1 ? resolvedStationIDs[0] : undefined;

  // Fetch runs with polling. When sorting by "elapsed" (a computed field),
  // we fetch with the default run_id sort and re-sort client-side.
  const serverSort = sortCol === "elapsed" ? "run_id" : sortCol;
  const runsQ = usePoll(
    () => {
      if (resolvedStationIDs.length === 0) {
        return Promise.resolve(emptyRunsResponse(pageSize));
      }
      return client.listInstanceRuns(instanceID, resolvedStationIDs, {
        limit: pageSize,
        cursor: cursor ?? undefined,
        sort: serverSort,
        order: sortDir,
      });
    },
    refreshInterval,
    [instanceID, stationQueryKey, pageSize, cursor, serverSort, sortDir]
  );

  const data = runsActive ? (runsQ.data as StationRunsResponse | null) : null;
  const rawRuns = data?.items ?? [];
  const hasNext = !!data?.next_cursor;
  // paused is a best-effort single-station field supplied by the gateway;
  // multi-station responses omit it and the badge stays hidden.
  const paused = singleStation ? data?.paused : undefined;
  // Task-only activity is independent of run cursor pagination and remains
  // available while the operator changes run pages.
  const taskOnly = data?.task_only ?? [];
  const acceptedTaskOnly = taskOnly.filter((task) => task.state === "accepted");
  const failedTaskOnly = taskOnly.filter((task) => task.state === "failed");

  // Elapsed is a computed field (from jobs, not a DB column), so sorting by
  // it is done client-side within the current page. All other sort columns
  // are handled server-side.
  const runs = useMemo(() => {
    if (sortCol !== "elapsed") return rawRuns;
    const sorted = [...rawRuns];
    sorted.sort((a, b) => {
      const cmp = elapsedToSeconds(a.elapsed_time || "") - elapsedToSeconds(b.elapsed_time || "");
      return sortDir === "ASC" ? cmp : -cmp;
    });
    return sorted;
  }, [rawRuns, sortCol, sortDir]);

  const resetRunView = () => {
    setCursor(null);
    setCursorStack([]);
    setSelected(new Set());
  };

  const applySelection = (next: StationSelection) => {
    let canonical = next;
    if (next.mode === "stations") {
      const ids = next.stationIDs.filter((id, index, arr) => !!id && arr.indexOf(id) === index);
      if (ids.length === 0) {
        canonical = { mode: "none" };
      } else if (
        stations.length > 0 &&
        sameStationSet(ids, stations.map((station) => station.station_id))
      ) {
        canonical = { mode: "all" };
      } else {
        canonical = { mode: "stations", stationIDs: ids };
      }
    }
    setSelectionState(canonical);
    resetRunView();
    const href = stationSelectionHref(instanceID, canonical);
    if (location.hash !== href) location.hash = href;
  };

  const isStationChecked = (stationID: string) => {
    if (selectionState.mode === "all") return true;
    if (selectionState.mode === "none") return false;
    return selectionState.stationIDs.includes(stationID);
  };

  const toggleStation = (stationID: string) => {
    const next = new Set(resolvedStationIDs);
    if (next.has(stationID)) next.delete(stationID);
    else next.add(stationID);
    applySelection({ mode: "stations", stationIDs: [...next] });
  };

  const toggleSort = (col: SortCol) => {
    if (sortCol === col) {
      setSortDir((d) => (d === "ASC" ? "DESC" : "ASC"));
    } else {
      setSortCol(col);
      setSortDir("DESC");
    }
    // Reset to first page on sort change.
    setCursor(null);
    setCursorStack([]);
  };
  const goNext = () => {
    if (!data?.next_cursor) return;
    setCursorStack((s) => [...s, cursor]);
    setCursor(data.next_cursor);
  };

  const goPrev = () => {
    if (cursorStack.length === 0) return;
    const prev = cursorStack[cursorStack.length - 1];
    setCursorStack((s) => s.slice(0, -1));
    setCursor(prev);
  };

  const changePageSize = (size: number) => {
    setPageSize(size);
    setCursor(null);
    setCursorStack([]);
  };

  const isTerminal = (state: string) =>
    state === "complete" || state === "failed" || state === "cancelled";

  const runKey = (run: StationRun) => `${run.task_id}/r${run.retry_index}`;

  const toggleSelected = (run: StationRun) => {
    setSelected((prev) => {
      const next = new Set(prev);
      const key = runKey(run);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const allSelected =
    runs.length > 0 && runs.every((r) => selected.has(runKey(r)));

  const toggleSelectAll = () => {
    setSelected((prev) =>
      runs.every((r) => prev.has(runKey(r)))
        ? new Set()
        : new Set(runs.map((r) => runKey(r)))
    );
  };

  const selectedRuns = useMemo(
    () => runs.filter((r) => selected.has(runKey(r))),
    [runs, selected]
  );
  const republishableRuns = useMemo(
    () =>
      selectedRuns.filter(
        (r) => r.state === "complete" || r.state === "failed" || r.state === "finalizing"
      ),
    [selectedRuns]
  );

  // Batch cancel: loop per-run cancels over the selected non-terminal runs;
  // failures are surfaced after the fact via the next refresh.
  const cancelSelected = async () => {
    const targets = selectedRuns.filter((r) => !isTerminal(r.state));
    for (const run of targets) {
      await client.cancelRun(instanceID, run.task_id, run.retry_index).catch(() => {});
    }
    runsQ.refresh();
  };

  const retryTaskOnly = async (taskID: string) => {
    await client.retryTask(instanceID, taskID).catch(() => {});
    runsQ.refresh();
  };

  const summary = selectionSummary(selectionState);
  const selectionTooltip =
    selectionState.mode === "stations"
      ? selectionState.stationIDs.join(", ")
      : summary;
  const noStationsMessage =
    selectionState.mode === "all" && stationsReady
      ? "No stations configured for this instance."
      : "No stations selected — use Select all or pick stations.";

  return (
    <div class="station-page">
      <div class="station-page-header">
        <div class="station-page-title-row">
          <a href="#/" class="back-link">← Dashboard</a>
          <h2 class="station-page-title">
            <span class="station-page-instance">{instanceID} / </span>
            <span class="station-filter" ref={filterRef}>
              <button
                type="button"
                class="station-filter-trigger"
                onClick={() => setFilterOpen((v) => !v)}
                aria-haspopup="true"
                aria-expanded={filterOpen}
                title={`Stations: ${selectionTooltip}`}
              >
                <span class="station-filter-summary">{summary}</span>
                <span class="station-filter-chevron" aria-hidden="true"> ▾</span>
              </button>
              {filterOpen && (
                <div class="station-filter-menu" role="group" aria-label="Station filter">
                  <div class="station-filter-actions">
                    <button
                      type="button"
                      class="secondary small"
                      onClick={() => applySelection({ mode: "all" })}
                    >
                      Select all
                    </button>
                    <button
                      type="button"
                      class="secondary small"
                      onClick={() => applySelection({ mode: "none" })}
                    >
                      Unselect all
                    </button>
                  </div>
                  <div class="station-filter-list">
                    {stations.map((station) => (
                      <label
                        class="station-filter-item"
                        key={station.station_id}
                        title={station.station_name || station.station_id}
                      >
                        <input
                          type="checkbox"
                          checked={isStationChecked(station.station_id)}
                          onChange={() => toggleStation(station.station_id)}
                          aria-label={`station ${station.station_id}`}
                        />
                        <span class="station-filter-id">{station.station_id}</span>
                        {station.station_name && station.station_name !== station.station_id && (
                          <span class="station-filter-name">{station.station_name}</span>
                        )}
                        {station.paused && (
                          <span class="station-filter-paused" title="station is paused">
                            paused
                          </span>
                        )}
                      </label>
                    ))}
                    {stations.length === 0 && (
                      <div class="station-filter-empty">
                        {stationsReady ? "No stations configured" : "Loading stations…"}
                      </div>
                    )}
                  </div>
                </div>
              )}
            </span>
          </h2>
          {singleStation && paused !== undefined && (
            <span
              class={paused ? "station-state-badge paused" : "station-state-badge active"}
              title={paused ? "station is paused: ready runs are not dispatched" : "station is active"}
            >
              {paused ? "paused" : "active"}
            </span>
          )}
          {isOperator && (
            <button
              class="secondary small"
              disabled={!singleStation}
              onClick={() => {
                if (!singleStation) return;
                const op = paused
                  ? client.unpauseStation(instanceID, singleStation)
                  : client.pauseStation(instanceID, singleStation);
                void op.then(() => runsQ.refresh());
              }}
              title={
                singleStation
                  ? paused
                    ? "Resume dispatching of this station's ready runs"
                    : "Stop dispatching this station's ready runs"
                  : "Select a single station to pause or resume"
              }
            >
              {singleStation ? (paused ? "▶ Resume" : "⏸ Pause") : "Pause / Resume"}
            </button>
          )}
          <button
            class="secondary small"
            disabled={!singleStation}
            onClick={() => {
              if (singleStation) setShowConfig(true);
            }}
            title={
              singleStation
                ? "Show resolved station configuration"
                : "Select a single station to view its config"
            }
          >
            Config
          </button>
          {isOperator && (
            <button
              class="secondary small"
              onClick={() => {
                setSelected(new Set());
                setSelectMode((v) => !v);
              }}
            >
              {selectMode ? "Done" : "Select"}
            </button>
          )}
          {isOperator && selectMode && (
            <span class="select-actions">
              <button
                class="secondary small"
                disabled={selectedRuns.length === 0}
                onClick={() => setBulkRepublishOpen(true)}
                title="Queue repeat publication for every selected eligible run"
              >
                repeat publish selected ({republishableRuns.length})
              </button>
              <button
                class="secondary small"
                disabled={selectedRuns.length === 0}
                onClick={() => void cancelSelected()}
                title="Cancel every selected non-terminal run"
              >
                cancel selected ({selectedRuns.filter((r) => !isTerminal(r.state)).length})
              </button>
              <button
                class="danger small"
                disabled={selectedRuns.length === 0}
                onClick={() =>
                  setDeleteTargets(
                    selectedRuns.map((r) => ({
                      taskID: r.task_id,
                      retryIndex: r.retry_index,
                      runID: r.run_id,
                    }))
                  )
                }
                title="Delete every selected run (with confirmation preview)"
              >
                delete selected ({selectedRuns.length})
              </button>
            </span>
          )}
        </div>
        {runsQ.error && <div class="degraded-msg">error: {runsQ.error.message}</div>}
        {stationListQ.error && (
          <div class="degraded-msg">station list error: {stationListQ.error.message}</div>
        )}
      </div>

      {showConfig && singleStation && (
        <StationConfigDialog
          instanceID={instanceID}
          stationID={singleStation}
          onClose={() => setShowConfig(false)}
        />
      )}

      {deleteTargets && (
        <DeleteDialog
          instanceID={instanceID}
          targets={deleteTargets}
          onClose={() => setDeleteTargets(null)}
          onDone={() => runsQ.refresh()}
        />
      )}

      {bulkRepublishOpen && selectedRuns.length > 0 && (
        <BulkPublicationDialog
          instanceID={instanceID}
          stationID={singleStation}
          runs={selectedRuns}
          onClose={() => setBulkRepublishOpen(false)}
          onAccepted={() => runsQ.refresh()}
        />
      )}

      {runsActive && (acceptedTaskOnly.length > 0 || failedTaskOnly.length > 0) && (
        <div class="task-only-activity">
          <TaskOnlyTable
            title="Queued — no run yet"
            kind="queued"
            items={acceptedTaskOnly}
            instanceID={instanceID}
            paused={paused}
            stationPaused={stationPaused}
            isOperator={isOperator}
            onRetry={(taskID) => void retryTaskOnly(taskID)}
            onDelete={(taskID) => setDeleteTargets([{ taskID }])}
          />
          <TaskOnlyTable
            title="Failed before run creation"
            kind="failed"
            items={failedTaskOnly}
            instanceID={instanceID}
            paused={paused}
            stationPaused={stationPaused}
            isOperator={isOperator}
            onRetry={(taskID) => void retryTaskOnly(taskID)}
            onDelete={(taskID) => setDeleteTargets([{ taskID }])}
          />
        </div>
      )}

      <div class="station-table-wrap">
        {!runsActive ? (
          <div class="station-empty">
            {allStationsLoading ? "Loading stations…" : noStationsMessage}
          </div>
        ) : runs.length === 0 && !runsQ.loading ? (
          taskOnly.length === 0 ? (
            <div class="station-empty">No runs or pending tasks found for this station.</div>
          ) : (
            <div class="station-empty">No runs on this page; task activity is shown above.</div>
          )
        ) : (
          <table class="station-table">
            <thead>
              <tr>
                {selectMode && (
                  <th class="select-col">
                    <input
                      type="checkbox"
                      aria-label="select all runs on this page"
                      checked={allSelected}
                      onChange={toggleSelectAll}
                    />
                  </th>
                )}
                <th
                  class={sortCol === "task_id" ? "sort-active" : "sortable"}
                  onClick={() => toggleSort("task_id")}
                >
                  Run ID {sortCol === "task_id" && (sortDir === "ASC" ? "▲" : "▼")}
                </th>
                <th
                  class={sortCol === "created_at" ? "sort-active" : "sortable"}
                  onClick={() => toggleSort("created_at")}
                >
                  Created {sortCol === "created_at" && (sortDir === "ASC" ? "▲" : "▼")}
                </th>
                <th>Working Root</th>
                <th>Node</th>
                <th
                  class={sortCol === "elapsed" ? "sort-active" : "sortable"}
                  onClick={() => toggleSort("elapsed")}
                >
                  Elapsed {sortCol === "elapsed" && (sortDir === "ASC" ? "▲" : "▼")}
                </th>
                <th
                  class={sortCol === "run_id" ? "sort-active" : "sortable"}
                  onClick={() => toggleSort("run_id")}
                >
                  Status {sortCol === "run_id" && (sortDir === "ASC" ? "▲" : "▼")}
                </th>
                {isOperator && <th class="actions-col">Actions</th>}
              </tr>
            </thead>
            <tbody>
              {runs.map((run) => {
                const kind = stateToKind(run.state);
                const ref = run.run_ref || `${run.task_id}/r${run.retry_index}`;
                const terminal = isTerminal(run.state);
                return (
                  <tr key={run.run_id}>
                    {selectMode && (
                      <td class="select-col">
                        <input
                          type="checkbox"
                          aria-label={`select ${ref}`}
                          checked={selected.has(runKey(run))}
                          onChange={() => toggleSelected(run)}
                        />
                      </td>
                    )}
                    <td class="run-id-cell">
                      <a
                        href={taskHref(instanceID, run.task_id, run.retry_index)}
                        target="_blank"
                        rel="noopener"
                        title="open task page for this run"
                      >
                        {ref}
                      </a>
                    </td>
                    <td class="mono">{fmtTime(run.created_at)}</td>
                    <td class="mono working-root-cell" title={run.working_root || ""}>
                      {run.working_root || "—"}
                    </td>
                    <td class="mono">{run.execution_node || "—"}</td>
                    <td class="mono">{run.elapsed_time || "—"}</td>
                    <td>
                      <button
                        class="status-btn"
                        data-kind={kind}
                        title={`${run.state} — click to open task page`}
                        onClick={() =>
                          window.open(taskHref(instanceID, run.task_id, run.retry_index), "_blank")
                        }
                      >
                        {run.state}
                      </button>
                    </td>
                    {isOperator && (
                      <td class="actions-col">
                        <button
                          class="secondary small row-cancel"
                          disabled={terminal}
                          title={terminal ? "nothing to cancel" : "cancel this run"}
                          onClick={() =>
                            void client
                              .cancelRun(instanceID, run.task_id, run.retry_index)
                              .then(() => runsQ.refresh())
                          }
                        >
                          Cancel
                        </button>{" "}
                        <button
                          class="icon-btn row-delete"
                          title="delete this run"
                          onClick={() =>
                            setDeleteTargets([
                              { taskID: run.task_id, retryIndex: run.retry_index, runID: run.run_id },
                            ])
                          }
                        >
                          🗑
                        </button>
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>

      {runsActive && (
        <div class="station-pagination">
          <div class="pagination-info">
            {data?.ordering && <span class="ordering">sorted: {data.ordering}</span>}
          </div>
          <div class="pagination-controls">
            <button
              class="secondary small"
              disabled={cursorStack.length === 0}
              onClick={goPrev}
            >
              ← Prev
            </button>
            <span class="page-num">
              {cursorStack.length + 1}
            </span>
            <button
              class="secondary small"
              disabled={!hasNext}
              onClick={goNext}
            >
              Next →
            </button>
            <select
              class="page-size-select"
              value={pageSize}
              onChange={(e) => changePageSize(Number((e.target as HTMLSelectElement).value))}
            >
              {PAGE_SIZE_OPTIONS.map((n) => (
                <option key={n} value={n}>{n} / page</option>
              ))}
            </select>
          </div>
        </div>
      )}
    </div>
  );
}
