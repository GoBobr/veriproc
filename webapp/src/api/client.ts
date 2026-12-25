import type {
  CancelAllResult,
  CleanReport,
  DashboardInstance,
  Identity,
  InstancesResponse,
  PreviewResponse,
  RepublishRequest,
  RepublishResponse,
  RunArtifactsResponse,
  SearchResponse,
  StationConfigResponse,
  StationRunsResponse,
  StationsResponse,
  SystemInfo,
  TreeResponse,
} from "./types";

// Lightweight typed HTTP client targeting the console gateway. Tokens are
// passed explicitly so the same client can be reused outside React.
export class ConsoleClient {
  constructor(private readonly token: string, private readonly base = "") {}

  private async send<T>(method: string, path: string, body?: unknown): Promise<T> {
    const res = await fetch(this.base + path, {
      method,
      headers: {
        ...(this.token ? { Authorization: `Bearer ${this.token}` } : {}),
        ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
      },
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const ct = res.headers.get("Content-Type") || "";
    let data: unknown = null;
    if (ct.includes("application/json")) {
      data = await res.json();
    } else {
      data = await res.text();
    }
    if (!res.ok) {
      const msg = (data as { error?: { message?: string } } | string) || "request failed";
      const message =
        typeof msg === "string"
          ? msg
          : msg.error?.message || `HTTP ${res.status}`;
      throw new Error(message);
    }
    return data as T;
  }

  instances = (): Promise<InstancesResponse> =>
    this.send("GET", "/api/console/instances");

  // identity resolves the effective identity for a credential. It accepts an
  // optional token override so the login flow can resolve a newly submitted
  // credential before the session is updated; otherwise it uses the client's
  // own token (or no credential, to discover an anonymous session).
  identity = (token?: string): Promise<Identity> => {
    const t = token !== undefined ? token : this.token;
    return fetch(this.base + "/api/console/identity", {
      method: "GET",
      headers: t ? { Authorization: `Bearer ${t}` } : {},
    }).then(async (res) => {
      const data = await res.json().catch(() => null);
      if (!res.ok) {
        const message =
          (data as { error?: { message?: string } } | null)?.error?.message ||
          `HTTP ${res.status}`;
        throw new Error(message);
      }
      return data as Identity;
    });
  };

  systemInfo = (): Promise<SystemInfo> =>
    this.send("GET", "/api/console/info");

  dashboard = (
    instanceID: string,
    since?: Date,
    completedInterval?: boolean
  ): Promise<DashboardInstance> => {
    const params = new URLSearchParams();
    if (since) params.set("since", since.toISOString());
    if (completedInterval) params.set("completed", "1");
    const qs = params.toString();
    return this.send("GET", `/api/console/instances/${encodeURIComponent(instanceID)}/dashboard${qs ? "?" + qs : ""}`);
  };

  listStationRuns = (
    instanceID: string,
    stationID: string,
    opts?: { limit?: number; cursor?: string; state?: string; sort?: string; order?: string }
  ): Promise<StationRunsResponse> => {
    const params = new URLSearchParams();
    if (opts?.limit) params.set("limit", String(opts.limit));
    if (opts?.cursor) params.set("cursor", opts.cursor);
    if (opts?.state) params.set("state", opts.state);
    if (opts?.sort) params.set("sort", opts.sort);
    if (opts?.order) params.set("order", opts.order);
    const qs = params.toString();
    return this.send(
      "GET",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/runs${qs ? "?" + qs : ""}`
    );
  };

  stations = (instanceID: string): Promise<StationsResponse> =>
    this.send("GET", `/api/console/instances/${enc(instanceID)}/stations`);

  listInstanceRuns = (
    instanceID: string,
    stationIDs: string[],
    opts?: { limit?: number; cursor?: string; state?: string; sort?: string; order?: string }
  ): Promise<StationRunsResponse> => {
    const params = new URLSearchParams();
    for (const stationID of stationIDs) params.append("station_id", stationID);
    if (opts?.limit) params.set("limit", String(opts.limit));
    if (opts?.cursor) params.set("cursor", opts.cursor);
    if (opts?.state) params.set("state", opts.state);
    if (opts?.sort) params.set("sort", opts.sort);
    if (opts?.order) params.set("order", opts.order);
    return this.send(
      "GET",
      `/api/console/instances/${enc(instanceID)}/runs?${params.toString()}`
    );
  };

  pauseStation = (instanceID: string, stationID: string) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/pause`,
      {}
    );

  stationConfig = (instanceID: string, stationID: string): Promise<StationConfigResponse> =>
    this.send(
      "GET",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/config`
    );

  unpauseStation = (instanceID: string, stationID: string) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/unpause`,
      {}
    );

  hideStationFailures = (instanceID: string, stationID: string) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/hide-failed`,
      {}
    );

  unhideStation = (instanceID: string, stationID: string) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/unhide-all`,
      {}
    );

  submitTask = (
    instanceID: string,
    stationID: string,
    body: { start: string; end: string; force?: boolean; client?: Record<string, unknown> }
  ) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/submissions`,
      body
    );

  cancelRun = (instanceID: string, taskID: string, retryIndex: number) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/cancel`,
      {}
    );

  // cancelAllRuns sweeps every non-terminal run on a station. The gateway
  // issues the per-run cancels; the pause state is never modified.
  cancelAllRuns = (instanceID: string, stationID: string, reason?: string) =>
    this.send<CancelAllResult>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/stations/${enc(stationID)}/cancel-all`,
      reason ? { reason } : {}
    );

  deleteTask = (instanceID: string, taskID: string, dryRun = false): Promise<CleanReport> =>
    this.send(
      "DELETE",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}${dryRun ? "?dry_run=true" : ""}`
    );

  deleteRun = (
    instanceID: string,
    taskID: string,
    retryIndex: number,
    dryRun = false
  ): Promise<CleanReport> =>
    this.send(
      "DELETE",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}${dryRun ? "?dry_run=true" : ""}`
    );

  hideRun = (instanceID: string, taskID: string, retryIndex: number, stationID: string) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/hide?station_id=${enc(stationID)}`,
      {}
    );

  // Hide a failed task that has no run. The gateway uses a console-local
  // task-only acknowledgment key; no run endpoint is called.
  hideTaskOnly = (instanceID: string, taskID: string, stationID: string) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/hide?station_id=${enc(stationID)}`,
      {}
    );

  retryTask = (instanceID: string, taskID: string) =>
    this.send<Record<string, unknown>>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/retry`,
      {}
    );

  getTask = (instanceID: string, taskID: string) =>
    this.send<Record<string, unknown>>(
      "GET",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}`
    );

  listTaskRuns = (instanceID: string, taskID: string) =>
    this.send<{ items: Record<string, unknown>[] }>(
      "GET",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs`
    );

  listRunArtifacts = (instanceID: string, taskID: string, retryIndex: number) =>
    this.send<RunArtifactsResponse>(
      "GET",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/artifacts`
    );

  republishRun = (
    instanceID: string,
    taskID: string,
    retryIndex: number,
    body: RepublishRequest
  ) =>
    this.send<RepublishResponse>(
      "POST",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/republish`,
      body
    );

  listTree = (instanceID: string, taskID: string, retryIndex: number, path: string) =>
    this.send<TreeResponse>(
      "GET",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/tree?path=${enc(path)}`
    );

  previewFile = (
    instanceID: string,
    taskID: string,
    retryIndex: number,
    path: string,
    opts?: { mode?: "head" | "tail"; limit?: number; offset?: number; around?: number }
  ) => {
    const params = new URLSearchParams({ path });
    if (opts?.mode) params.set("mode", opts.mode);
    if (opts?.limit) params.set("limit", String(opts.limit));
    if (opts?.offset !== undefined) params.set("offset", String(opts.offset));
    if (opts?.around !== undefined) params.set("around", String(opts.around));
    return this.send<PreviewResponse>(
      "GET",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/file?${params}`
    );
  };

  searchFile = (
    instanceID: string,
    taskID: string,
    retryIndex: number,
    path: string,
    query: string,
    opts?: { cursor?: string; direction?: "forward" | "backward" }
  ) => {
    const params = new URLSearchParams({ path, q: query });
    if (opts?.cursor) params.set("cursor", opts.cursor);
    if (opts?.direction) params.set("direction", opts.direction);
    return this.send<SearchResponse>(
      "GET",
      `/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/search?${params}`
    );
  };

  fetchImageBlob = async (
    instanceID: string,
    taskID: string,
    retryIndex: number,
    path: string
  ): Promise<string> => {
    const params = new URLSearchParams({ path });
    const url = `${this.base}/api/console/instances/${enc(instanceID)}/tasks/${enc(taskID)}/runs/${retryIndex}/image?${params}`;
    const res = await fetch(url, {
      headers: this.token ? { Authorization: `Bearer ${this.token}` } : {},
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const blob = await res.blob();
    return URL.createObjectURL(blob);
  };
}

function enc(s: string) {
  return encodeURIComponent(s);
}
