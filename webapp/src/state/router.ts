import { useEffect, useState } from "preact/hooks";

// Hash-based router suitable for an SPA served from a single index.html.
// Routes:
//   #/                                              → dashboard
//   #/instances/{id}/tasks/{taskId}                 → task detail
//   #/instances/{id}/stations/{stationId}           → station activity view
// Path segments are returned through useRoute().
export type StationSelection =
  | { mode: "all" }
  | { mode: "none" }
  | { mode: "stations"; stationIDs: string[] };

export interface Route {
  page: "dashboard" | "task" | "station" | "login";
  instanceID?: string;
  taskID?: string;
  retryIndex?: number;
  stationID?: string;
  stationSelection?: StationSelection;
}

function uniqueIDs(ids: string[]): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const id of ids) {
    if (!id || seen.has(id)) continue;
    seen.add(id);
    out.push(id);
  }
  return out;
}

function parseHash(): Route {
  const raw = location.hash.startsWith("#") ? location.hash.slice(1) : location.hash;
  if (!raw || raw === "/" || raw === "") return { page: "dashboard" };
  const [h, query = ""] = raw.split("?", 2);
  const parts = h.split("/").filter(Boolean);
  if (parts[0] === "instances" && parts[2] === "tasks") {
    return {
      page: "task",
      instanceID: decodeURIComponent(parts[1]),
      taskID: decodeURIComponent(parts[3] || ""),
      retryIndex: parts[5] !== undefined ? Number(parts[5]) : undefined,
    };
  }
  if (parts[0] === "instances" && parts[2] === "stations") {
    const instanceID = decodeURIComponent(parts[1]);
    const stationID = parts[3] ? decodeURIComponent(parts[3]) : undefined;
    const params = new URLSearchParams(query);
    const mode = params.get("mode");
    let stationSelection: StationSelection;
    if (mode === "all") {
      stationSelection = { mode: "all" };
    } else if (mode === "none") {
      stationSelection = { mode: "none" };
    } else {
      const stationIDs = uniqueIDs(params.getAll("stations").filter(Boolean));
      if (stationIDs.length > 0) {
        stationSelection = { mode: "stations", stationIDs };
      } else if (stationID) {
        stationSelection = { mode: "stations", stationIDs: [stationID] };
      } else {
        stationSelection = { mode: "all" };
      }
    }
    return { page: "station", instanceID, stationID, stationSelection };
  }
  return { page: "dashboard" };
}

export function useRoute(): Route {
  const [route, setRoute] = useState<Route>(parseHash());
  useEffect(() => {
    const fn = () => setRoute(parseHash());
    window.addEventListener("hashchange", fn);
    return () => window.removeEventListener("hashchange", fn);
  }, []);
  return route;
}

export function taskHref(instanceID: string, taskID: string, retryIndex?: number): string {
  let h = `#/instances/${encodeURIComponent(instanceID)}/tasks/${encodeURIComponent(taskID)}`;
  if (retryIndex !== undefined) h += `/runs/${retryIndex}`;
  return h;
}

export function stationHref(instanceID: string, stationID: string): string {
  return `#/instances/${encodeURIComponent(instanceID)}/stations/${encodeURIComponent(stationID)}`;
}

export function stationSelectionHref(instanceID: string, selection: StationSelection): string {
  const base = `#/instances/${encodeURIComponent(instanceID)}/stations`;
  if (selection.mode === "all") return `${base}?mode=all`;
  if (selection.mode === "none") return `${base}?mode=none`;
  const ids = uniqueIDs(selection.stationIDs);
  if (ids.length === 1) return stationHref(instanceID, ids[0]);
  const params = new URLSearchParams();
  for (const id of ids) params.append("stations", id);
  return `${base}?${params.toString()}`;
}
