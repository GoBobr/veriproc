import { useEffect, useRef, useState } from "preact/hooks";
import { useAuth } from "../state/auth";
import { useFetch, usePoll } from "../state/poll";
import { DeleteDialog, type DeleteTarget } from "../components/DeleteDialog";
import { PublicationDialog } from "../components/PublicationDialog";
import { stationHref } from "../state/router";
import type { ComponentChildren } from "preact";
import type {
  PreviewResponse,
  Publication,
  RunArtifactsResponse,
  SearchDirection,
  SearchMatch,
  SearchResponse,
  TreeEntry,
  TreeResponse,
} from "../api/types";

interface Props {
  instanceID: string;
  taskID: string;
  initialRetry?: number;
}

// Format an ISO-8601 timestamp to millisecond precision (drop sub-ms digits).
function fmtTime(raw: unknown): string {
  if (!raw || raw === "—") return "—";
  const s = String(raw);
  // Replace trailing nanoseconds (7-9 fractional digits) with ms (3 digits).
  return s.replace(/(\.(\d{3}))\d+(Z|[+-]\d{2}:\d{2})?$/, "$1$3");
}

const TERMINAL_STATES = new Set(["complete", "failed", "cancelled"]);
const POLL_INTERVAL_MS = 3000;

export function TaskPage({ instanceID, taskID, initialRetry }: Props) {
  const { client, session } = useAuth();
  // Poll while active; stop once the task reaches a terminal state.
  const [taskTerminal, setTaskTerminal] = useState(false);
  const pollInterval = taskTerminal ? 0 : POLL_INTERVAL_MS;
  const taskQ = usePoll(() => client.getTask(instanceID, taskID), pollInterval, [instanceID, taskID]);
  const runsQ = usePoll(() => client.listTaskRuns(instanceID, taskID), pollInterval, [instanceID, taskID]);

  const runs = (runsQ.data?.items ?? []) as Array<Record<string, unknown>>;
  const [retryIndex, setRetryIndex] = useState<number | null>(initialRetry ?? null);
  const [workingRoot, setWorkingRoot] = useState<string | null>(null);
  const taskState = String(taskQ.data?.state ?? "");
  const isOperator = session?.role === "operator";

  // Stop polling once we observe a terminal state.
  useEffect(() => {
    if (taskState && TERMINAL_STATES.has(taskState)) setTaskTerminal(true);
    else if (taskState) setTaskTerminal(false);
  }, [taskState]);
  // Derive the state of the currently selected run so we can show Cancel.
  const selectedRun = retryIndex !== null
    ? runs.find((r) => Number(r.retry_index ?? 0) === retryIndex)
    : null;
  const selectedRunState = String(selectedRun?.state ?? "");
  const selectedRunFailureStage = String(selectedRun?.failure_stage ?? "");
  const publicationFailed = selectedRunFailureStage === "publication";
  // Execution retry cannot recover a publication failure and would violate
  // the same-run recovery contract. Use repeat publication instead.
  const canRetry =
    isOperator && !publicationFailed &&
    (taskState === "failed" || taskState === "cancelled");
  const executionNode = String(selectedRun?.execution_node ?? "");
  const elapsedTime = String(selectedRun?.elapsed_time ?? "");
  const selectedRunFailure = String(selectedRun?.failure_summary ?? selectedRun?.failure_reason ?? "");
  const canCancel = isOperator && (selectedRunState === "running" || selectedRunState === "queued");
  // Destructive actions: available for operators regardless of run state —
  // the console relay cancels non-terminal targets before deleting.
  const [deleteTargets, setDeleteTargets] = useState<DeleteTarget[] | null>(null);
  // Publication retry is asynchronous: after enqueue, keep polling the
  // ordinary run/artifact representations until the queued work settles.
  const [republishOpen, setRepublishOpen] = useState(false);
  const [publicationWatch, setPublicationWatch] = useState(false);
  const artifactsQ = usePoll<RunArtifactsResponse>(
    () => retryIndex === null
      ? Promise.resolve({ items: [] })
      : client.listRunArtifacts(instanceID, taskID, retryIndex),
    publicationWatch ? 2000 : (taskTerminal ? 0 : POLL_INTERVAL_MS),
    [instanceID, taskID, retryIndex, publicationWatch, taskTerminal]
  );
  const outputPublications: Publication[] = [];
  let hasValidatedPublication = false;
  for (const artifact of artifactsQ.data?.items ?? []) {
    const pubs = artifact.publication_summary?.publications ?? [];
    if (artifact.logical_type === "output" && pubs.length > 0) {
      hasValidatedPublication = true;
      outputPublications.push(...pubs);
    }
  }
  const canRepublish = isOperator && retryIndex !== null && hasValidatedPublication;
  // Task-level failure summary (e.g. a fatal preparation error that occurs
  // before any run is created). Surfaced only when no run carries its own
  // failure detail, so we don't duplicate the per-run reason below.
  const taskFailure = String(taskQ.data?.failure_summary ?? "");
  const showTaskFailure = taskState === "failed" && runs.length === 0 && taskFailure !== "";

  useEffect(() => {
    if (retryIndex === null && runs.length > 0) {
      const latest = runs.reduce(
        (acc, r) => Math.max(acc, Number(r.retry_index ?? 0)),
        -1
      );
      if (latest >= 0) setRetryIndex(latest);
    }
  }, [runs, retryIndex]);

  // Clear working root whenever the selected run changes so we don't briefly
  // display the previous run's path while the new tree query is in flight.
  useEffect(() => { setWorkingRoot(null); }, [retryIndex]);

  // After a successful delete: a deleted task no longer exists here, so
  // navigate away — to the station page when known, else the dashboard. A
  // deleted run stays on the page with the selection cleared and a refresh.
  const onDeleteDone = () => {
    if (deleteTargets?.length === 1 && deleteTargets[0].retryIndex === undefined) {
      const stationID = String(taskQ.data?.station_id ?? "");
      location.hash = stationID ? stationHref(instanceID, stationID) : "#/";
      return;
    }
    setRetryIndex(null);
    taskQ.refresh();
    runsQ.refresh();
  };

  return (
    <div class="task-page">
      {deleteTargets && (
        <DeleteDialog
          instanceID={instanceID}
          targets={deleteTargets}
          onClose={() => setDeleteTargets(null)}
          onDone={onDeleteDone}
        />
      )}
      {republishOpen && retryIndex !== null && (
        <PublicationDialog
          key={retryIndex}
          instanceID={instanceID}
          taskID={taskID}
          retryIndex={retryIndex}
          publications={outputPublications}
          onClose={() => setRepublishOpen(false)}
          onAccepted={() => {
            setPublicationWatch(true);
            artifactsQ.refresh();
            runsQ.refresh();
            taskQ.refresh();
          }}
        />
      )}
      <div class="task-header">
        <div class="task-title-row">
          <h2><span class="task-instance-prefix">{instanceID} / </span>{taskID}</h2>
          {canRetry && (
            <button
              class="primary small"
              onClick={() => {
                void client.retryTask(instanceID, taskID).then((out) => {
                  if (out.retry_index !== undefined) setRetryIndex(Number(out.retry_index));
                  taskQ.refresh();
                  runsQ.refresh();
                });
              }}
            >
              restart
            </button>
          )}
          {canCancel && retryIndex !== null && (
            <button
              class="secondary small"
              style={{ color: "var(--danger)", borderColor: "var(--slot-failed)" }}
              onClick={() => {
                void client.cancelRun(instanceID, taskID, retryIndex).then(() => {
                  taskQ.refresh();
                  runsQ.refresh();
                });
              }}
            >
              cancel
            </button>
          )}
          {canRepublish && (
            <button
              class="secondary small"
              title="Repeat publication"
              onClick={() => setRepublishOpen(true)}
            >
              repeat publication
            </button>
          )}
          {isOperator && retryIndex !== null && (
            <button
              class="secondary small"
              onClick={() => setDeleteTargets([{ taskID, retryIndex }])}
              title="Delete the current run (with confirmation preview)"
            >
              delete run
            </button>
          )}
          {isOperator && (
            <button
              class="secondary small"
              onClick={() => setDeleteTargets([{ taskID }])}
              title="Delete the task and all of its runs (with confirmation preview)"
            >
              delete task
            </button>
          )}
        </div>
        {taskQ.error && <div class="degraded-msg">task: {taskQ.error.message}</div>}
        {taskQ.data && (
          <div class="task-meta">
            <div>station<span>{String(taskQ.data.station_id ?? "—")}</span></div>
            <div>node<span>{executionNode || "—"}</span></div>
            <div>state<span>{selectedRunState || String(taskQ.data.state ?? "—")}</span></div>
            <div>window<span>{fmtTime(taskQ.data.start)} – {fmtTime(taskQ.data.end)}</span></div>
            <div>created<span>{fmtTime(selectedRun?.created_at ?? taskQ.data.created_at)}</span></div>
            <div>elapsed<span>{elapsedTime || "—"}</span></div>
          </div>
        )}
        {runs.length > 0 && (
          <div class="run-selector">
            run:
            {runs.map((r) => {
              const idx = Number(r.retry_index ?? 0);
              const st = String(r.state ?? "");
              const isBad = st === "failed" || st === "cancelled";
              const cls = [retryIndex === idx ? "active" : "", isBad ? "run-failed" : ""].filter(Boolean).join(" ");
              return (
                <button
                  key={idx}
                  class={cls}
                  onClick={() => setRetryIndex(idx)}
                >
                  r{idx}
                </button>
              );
            })}
          </div>
        )}
        {selectedRun && (selectedRunState === "failed" || selectedRunState === "cancelled") && selectedRunFailure && (
          <div class="run-failure-reason">
            r{retryIndex} {selectedRunState}
            <span>{selectedRunFailure}</span>
          </div>
        )}
        {showTaskFailure && (
          <div class="run-failure-reason">
            {taskState}
            <span>{taskFailure}</span>
          </div>
        )}
        {workingRoot && (
          <div class="working-root">
            <span class="working-root-label">working root</span>
            <span class="working-root-path">{workingRoot}</span>
          </div>
        )}
      </div>
      {retryIndex !== null && runs.length > 0 && (
        <RunBrowser
          instanceID={instanceID}
          taskID={taskID}
          retryIndex={retryIndex}
          onWorkingRoot={setWorkingRoot}
        />
      )}
    </div>
  );
}

interface PreviewState {
  path: string;
  kind: string;
  content: string;
  startOffset: number;
  endOffset: number;
  size: number;
  modTime?: string;
  createdAt?: string;
  reason?: string;
  truncated: boolean;
  chunkBytes: number;
}

interface SearchState {
  query: string;
  path: string;
  matches: SearchMatch[];
  nextCursor: string | null;
  size: number;
  modTime?: string;
}

interface NavSearchState {
  query: string;
  path: string;
  direction: SearchDirection;
  matches: SearchMatch[];
  currentIndex: number;
  backwardCursor: string | null;
  forwardCursor: string | null;
  atStart: boolean;
  atEnd: boolean;
  size: number;
  modTime?: string;
}

interface MatchWindowState {
  path: string;
  query: string;
  retryIndex: number;
  reloadTick: number;
  lineNumber: number;
  byteOffset: number;
  preview: PreviewState;
  aroundOffset: number;
}

function toPreviewState(path: string, data: PreviewResponse): PreviewState {
  return {
    path,
    kind: data.kind,
    content: data.content ?? "",
    startOffset: data.offset,
    endOffset: data.offset + data.bytes_returned,
    size: data.size,
    modTime: data.mod_time,
    createdAt: data.created_at,
    reason: data.reason,
    truncated: data.truncated,
    chunkBytes: Math.max(1, data.bytes_returned),
  };
}

function previewCoversByteOffset(preview: PreviewState, byteOffset: number): boolean {
  return byteOffset >= preview.startOffset && byteOffset < preview.endOffset;
}

function previewContainsMatch(preview: PreviewState, query: string, byteOffset: number): boolean {
  if (!previewCoversByteOffset(preview, byteOffset)) return false;
  const relative = byteOffset - preview.startOffset;
  const idx = byteOffsetToStringIndex(preview.content, relative);
  if (idx > 0 && preview.content[idx - 1] !== "\n") return false;
  const nl = preview.content.indexOf("\n", idx);
  const lineEnd = nl < 0 ? preview.content.length : nl;
  return preview.content.slice(idx, lineEnd).toLowerCase().includes(query.toLowerCase());
}

function navStateFromForwardResponse(
  res: SearchResponse,
  query: string,
  path: string,
  direction: SearchDirection
): NavSearchState {
  const matches = res.matches ?? [];
  const next = res.next_cursor || null;
  return {
    query,
    path,
    direction,
    matches,
    currentIndex: matches.length === 0 ? -1 : 0,
    backwardCursor: null,
    forwardCursor: next,
    atStart: true,
    atEnd: !next,
    size: res.size,
    modTime: res.mod_time,
  };
}

function navStateFromBackwardResponse(
  res: SearchResponse,
  query: string,
  path: string,
  direction: SearchDirection
): NavSearchState {
  const matches = [...(res.matches ?? [])].reverse();
  const next = res.next_cursor || null;
  return {
    query,
    path,
    direction,
    matches,
    currentIndex: matches.length - 1,
    backwardCursor: next,
    forwardCursor: null,
    atStart: !next,
    atEnd: true,
    size: res.size,
    modTime: res.mod_time,
  };
}

function RunBrowser({
  instanceID,
  taskID,
  retryIndex,
  onWorkingRoot,
}: {
  instanceID: string;
  taskID: string;
  retryIndex: number;
  onWorkingRoot: (root: string) => void;
}) {
  const { client } = useAuth();
  const [path, setPath] = useState("");
  const [previewPath, setPreviewPath] = useState<string | null>(null);
  const [previewIsImage, setPreviewIsImage] = useState(false);
  const [symlinkInfo, setSymlinkInfo] = useState<TreeEntry | null>(null);
  const [imageBlobURL, setImageBlobURL] = useState<string | null>(null);
  const prevBlobRef = useRef<string | null>(null);
  const [previewMode, setPreviewMode] = useState<"head" | "tail">("head");
  const [follow, setFollow] = useState(false);
  const [wrap, setWrap] = useState(false);
  const [preview, setPreview] = useState<PreviewState | null>(null);
  const [previewErr, setPreviewErr] = useState<Error | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [reloadTick, setReloadTick] = useState(0);
  const [searchInput, setSearchInput] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [filterMatches, setFilterMatches] = useState(false);
  const [direction, setDirection] = useState<SearchDirection>("forward");
  const [search, setSearch] = useState<SearchState | null>(null);
  const [searchLoading, setSearchLoading] = useState(false);
  const [searchErr, setSearchErr] = useState<string | null>(null);
  const [loadingMatches, setLoadingMatches] = useState(false);
  const [navSearch, setNavSearch] = useState<NavSearchState | null>(null);
  const [navLoading, setNavLoading] = useState(false);
  const [navErr, setNavErr] = useState<string | null>(null);
  const [navPageLoading, setNavPageLoading] = useState(false);
  const [matchWindow, setMatchWindow] = useState<MatchWindowState | null>(null);
  const [matchWindowLoading, setMatchWindowLoading] = useState(false);
  const [matchWindowErr, setMatchWindowErr] = useState<Error | null>(null);
  const searchReqRef = useRef(0);
  const navReqRef = useRef(0);
  const windowReqRef = useRef(0);
  const previewPaneRef = useRef<HTMLDivElement | null>(null);
  const treeQ = useFetch<TreeResponse>(
    () => client.listTree(instanceID, taskID, retryIndex, path),
    [instanceID, taskID, retryIndex, path]
  );

  useEffect(() => {
    if (treeQ.data?.working_root) onWorkingRoot(treeQ.data.working_root);
  }, [treeQ.data?.working_root]);

  // Debounce search input so whole-file scans follow operator typing.
  useEffect(() => {
    const timer = setTimeout(() => setDebouncedQuery(searchInput.trim()), 200);
    return () => clearTimeout(timer);
  }, [searchInput]);

  // Fetch image as blob URL (with auth header) whenever an image file is selected.
  useEffect(() => {
    if (prevBlobRef.current) {
      URL.revokeObjectURL(prevBlobRef.current);
      prevBlobRef.current = null;
      setImageBlobURL(null);
    }
    if (!previewPath || !previewIsImage || symlinkInfo) return;
    let cancelled = false;
    client.fetchImageBlob(instanceID, taskID, retryIndex, previewPath).then((url) => {
      if (cancelled) { URL.revokeObjectURL(url); return; }
      prevBlobRef.current = url;
      setImageBlobURL(url);
    }).catch(() => {});
    return () => { cancelled = true; };
  }, [previewPath, previewIsImage, retryIndex, reloadTick, symlinkInfo]);

  // Load the initial preview window for the selected file and mode.
  useEffect(() => {
    if (!previewPath || previewIsImage || symlinkInfo) {
      setPreview(null);
      setPreviewErr(null);
      setPreviewLoading(false);
      return;
    }
    let cancelled = false;
    setPreviewErr(null);
    setPreviewLoading(true);
    client.previewFile(instanceID, taskID, retryIndex, previewPath, { mode: previewMode })
      .then((data) => {
        if (cancelled) return;
        setPreview(toPreviewState(previewPath, data));
      })
      .catch((e) => {
        if (cancelled) return;
        setPreview(null);
        setPreviewErr(e as Error);
      })
      .finally(() => {
        if (!cancelled) setPreviewLoading(false);
      });
    return () => { cancelled = true; };
  }, [instanceID, taskID, retryIndex, previewPath, previewIsImage, previewMode, reloadTick, symlinkInfo]);

  // Poll the tail while follow is enabled, replacing the accumulated window
  // with the latest tail view.
  useEffect(() => {
    if (!follow || !previewPath || previewIsImage || symlinkInfo) return;
    let cancelled = false;
    const timer = setInterval(async () => {
      try {
        const data = await client.previewFile(instanceID, taskID, retryIndex, previewPath, { mode: "tail" });
        if (cancelled) return;
        setPreview(toPreviewState(previewPath, data));
        setPreviewErr(null);
        if (previewPaneRef.current) {
          previewPaneRef.current.scrollTop = previewPaneRef.current.scrollHeight;
        }
      } catch (e) {
        if (!cancelled) setPreviewErr(e as Error);
      }
    }, 2000);
    return () => { cancelled = true; clearInterval(timer); };
  }, [follow, previewPath, previewIsImage, retryIndex, symlinkInfo]);

  const textKind = preview?.kind === "text" || preview?.kind === "log";

  // Filtered whole-file search. Each query change starts at the beginning;
  // the server paginates matching lines with an opaque continuation cursor.
  useEffect(() => {
    const q = debouncedQuery;
    if (!previewPath || previewIsImage || symlinkInfo || !q || !textKind || !filterMatches) {
      searchReqRef.current++;
      setSearch(null);
      setSearchErr(null);
      setSearchLoading(false);
      return;
    }
    let cancelled = false;
    const reqId = ++searchReqRef.current;
    setSearch(null);
    setSearchErr(null);
    setSearchLoading(true);
    client.searchFile(instanceID, taskID, retryIndex, previewPath, q)
      .then((res) => {
        if (cancelled || reqId !== searchReqRef.current) return;
        setSearch({
          query: q,
          path: previewPath,
          matches: res.matches ?? [],
          nextCursor: res.next_cursor || null,
          size: res.size,
          modTime: res.mod_time,
        });
      })
      .catch((e) => {
        if (cancelled || reqId !== searchReqRef.current) return;
        setSearch(null);
        setSearchErr((e as Error).message);
      })
      .finally(() => {
        if (!cancelled && reqId === searchReqRef.current) setSearchLoading(false);
      });
    return () => { cancelled = true; };
  }, [debouncedQuery, previewPath, previewIsImage, retryIndex, symlinkInfo, reloadTick, textKind, filterMatches]);

  // Unfiltered whole-file search starts from the boundary for the active
  // direction: BOF for forward, EOF for backward.
  useEffect(() => {
    const q = debouncedQuery;
    if (!previewPath || previewIsImage || symlinkInfo || !q || !textKind || filterMatches) {
      navReqRef.current++;
      setNavSearch(null);
      setNavErr(null);
      setNavLoading(false);
      setNavPageLoading(false);
      return;
    }
    let cancelled = false;
    const reqId = ++navReqRef.current;
    setNavSearch(null);
    setNavErr(null);
    setNavLoading(true);
    setNavPageLoading(false);
    setMatchWindow(null);
    setMatchWindowErr(null);
    setMatchWindowLoading(false);
    client.searchFile(instanceID, taskID, retryIndex, previewPath, q, { direction })
      .then((res) => {
        if (cancelled || reqId !== navReqRef.current) return;
        setNavSearch(
          direction === "backward"
            ? navStateFromBackwardResponse(res, q, previewPath, direction)
            : navStateFromForwardResponse(res, q, previewPath, direction)
        );
      })
      .catch((e) => {
        if (cancelled || reqId !== navReqRef.current) return;
        setNavSearch(null);
        setNavErr((e as Error).message);
      })
      .finally(() => {
        if (!cancelled && reqId === navReqRef.current) setNavLoading(false);
      });
    return () => { cancelled = true; };
  }, [debouncedQuery, previewPath, previewIsImage, retryIndex, symlinkInfo, reloadTick, textKind, filterMatches, direction]);

  const currentMatch = navSearch && navSearch.currentIndex >= 0
    ? navSearch.matches[navSearch.currentIndex] ?? null
    : null;
  const currentByteOffset = currentMatch?.byte_offset;
  const currentLineNumber = currentMatch?.line_number;

  // Fetch a bounded, line-aligned preview window around the current match.
  // If the already-loaded window also contains the target match (multiple
  // matches in one visible page), reuse it and only move the highlight/scroll.
  useEffect(() => {
    if (filterMatches || !previewPath || previewIsImage || symlinkInfo || !debouncedQuery || currentByteOffset === undefined) {
      windowReqRef.current++;
      setMatchWindow(null);
      setMatchWindowErr(null);
      setMatchWindowLoading(false);
      return;
    }
    if (
      matchWindow &&
      matchWindow.path === previewPath &&
      matchWindow.query === debouncedQuery &&
      matchWindow.retryIndex === retryIndex &&
      matchWindow.reloadTick === reloadTick &&
      (matchWindow.byteOffset === currentByteOffset || previewContainsMatch(matchWindow.preview, debouncedQuery, currentByteOffset))
    ) {
      setMatchWindowErr(null);
      setMatchWindowLoading(false);
      return;
    }
    let cancelled = false;
    const reqId = ++windowReqRef.current;
    setMatchWindow(null);
    setMatchWindowErr(null);
    setMatchWindowLoading(true);
    client.previewFile(instanceID, taskID, retryIndex, previewPath, { around: currentByteOffset })
      .then((data) => {
        if (cancelled || reqId !== windowReqRef.current) return;
        setMatchWindow({
          path: previewPath,
          query: debouncedQuery,
          retryIndex,
          reloadTick,
          lineNumber: currentLineNumber ?? 0,
          byteOffset: currentByteOffset,
          preview: toPreviewState(previewPath, data),
          aroundOffset: data.around_offset ?? 0,
        });
      })
      .catch((e) => {
        if (cancelled || reqId !== windowReqRef.current) return;
        setMatchWindow(null);
        setMatchWindowErr(e as Error);
      })
      .finally(() => {
        if (!cancelled && reqId === windowReqRef.current) setMatchWindowLoading(false);
      });
    return () => { cancelled = true; };
  }, [filterMatches, previewPath, previewIsImage, retryIndex, symlinkInfo, debouncedQuery, currentByteOffset, currentLineNumber, reloadTick]);

  useEffect(() => {
    if (!matchWindow || matchWindowLoading) return;
    const mark = previewPaneRef.current?.querySelector("mark.current-match") as HTMLElement | null;
    if (mark && typeof mark.scrollIntoView === "function") {
      mark.scrollIntoView({ block: "center", inline: "nearest" });
    }
  }, [matchWindow, matchWindowLoading, currentByteOffset, currentLineNumber]);

  const loadMorePreview = async () => {
    if (!preview || loadingMore || !textKind) return;
    const canLoad = previewMode === "head"
      ? preview.endOffset < preview.size
      : preview.startOffset > 0;
    if (!canLoad) return;
    setLoadingMore(true);
    try {
      let resp: PreviewResponse;
      if (previewMode === "head") {
        resp = await client.previewFile(instanceID, taskID, retryIndex, preview.path, {
          mode: "head",
          offset: preview.endOffset,
          limit: preview.chunkBytes,
        });
      } else {
        const end = preview.startOffset;
        const start = Math.max(0, end - preview.chunkBytes);
        resp = await client.previewFile(instanceID, taskID, retryIndex, preview.path, {
          mode: "tail",
          offset: start,
          limit: Math.max(1, end - start),
        });
      }
      setPreview((prev) => {
        if (!prev || prev.path !== preview.path) return prev;
        if (previewMode === "head") {
          const nextEnd = resp.bytes_returned > 0
            ? resp.offset + resp.bytes_returned
            : resp.size;
          return {
            ...prev,
            content: prev.content + (resp.content ?? ""),
            endOffset: Math.max(prev.endOffset, nextEnd),
            size: resp.size,
            kind: resp.kind,
            modTime: resp.mod_time,
            createdAt: resp.created_at,
            reason: resp.reason,
            truncated: resp.truncated,
          };
        }
        const requestedStart = Math.max(0, prev.startOffset - prev.chunkBytes);
        const nextStart = resp.bytes_returned > 0 ? resp.offset : requestedStart;
        return {
          ...prev,
          content: (resp.content ?? "") + prev.content,
          startOffset: Math.min(prev.startOffset, nextStart),
          size: resp.size,
          kind: resp.kind,
          modTime: resp.mod_time,
          createdAt: resp.created_at,
          reason: resp.reason,
          truncated: resp.truncated,
        };
      });
    } catch (e) {
      setPreviewErr(e as Error);
    } finally {
      setLoadingMore(false);
    }
  };

  const loadMoreMatches = async () => {
    if (!search?.nextCursor || loadingMatches || !previewPath) return;
    setLoadingMatches(true);
    const reqId = searchReqRef.current;
    try {
      const res = await client.searchFile(
        instanceID, taskID, retryIndex, previewPath, search.query,
        { cursor: search.nextCursor }
      );
      if (reqId !== searchReqRef.current) return;
      setSearch((prev) => prev ? {
        ...prev,
        matches: [...prev.matches, ...(res.matches ?? [])],
        nextCursor: res.next_cursor || null,
        size: res.size,
        modTime: res.mod_time,
      } : prev);
    } catch {
      // The file may have changed between pages: restart from the beginning.
      if (reqId === searchReqRef.current) {
        setSearch(null);
        setSearchErr(null);
        setReloadTick((t) => t + 1);
      }
    } finally {
      setLoadingMatches(false);
    }
  };

  const clearSearch = () => {
    searchReqRef.current++;
    navReqRef.current++;
    windowReqRef.current++;
    setSearchInput("");
    setDebouncedQuery("");
    setSearch(null);
    setSearchErr(null);
    setSearchLoading(false);
    setLoadingMatches(false);
    setNavSearch(null);
    setNavErr(null);
    setNavLoading(false);
    setNavPageLoading(false);
    setMatchWindow(null);
    setMatchWindowErr(null);
    setMatchWindowLoading(false);
    setDirection("forward");
  };

  const navigateMatch = async (action: "prev" | "next") => {
    if (!navSearch || navSearch.currentIndex < 0 || !previewPath || !debouncedQuery || filterMatches || navLoading || navPageLoading) {
      return;
    }
    const state = navSearch;
    const reqId = ++navReqRef.current;
    const step = state.direction === "forward"
      ? (action === "next" ? 1 : -1)
      : (action === "next" ? -1 : 1);
    const target = state.currentIndex + step;
    if (target >= 0 && target < state.matches.length) {
      setNavSearch({ ...state, currentIndex: target });
      return;
    }
    setNavPageLoading(true);
    try {
      if (target >= state.matches.length) {
        if (!state.atEnd && state.forwardCursor) {
          const res = await client.searchFile(instanceID, taskID, retryIndex, state.path, state.query, {
            cursor: state.forwardCursor,
            direction: "forward",
          });
          if (reqId !== navReqRef.current) return;
          const nextMatches = res.matches ?? [];
          setNavSearch({
            ...state,
            matches: nextMatches.length > 0 ? [...state.matches, ...nextMatches] : state.matches,
            currentIndex: nextMatches.length > 0 ? state.matches.length : state.currentIndex,
            forwardCursor: res.next_cursor || null,
            atEnd: !res.next_cursor,
          });
          return;
        }
        // Wrap to the first match in the file (BOF).
        if (state.atStart) {
          setNavSearch({ ...state, currentIndex: 0 });
          return;
        }
        const res = await client.searchFile(instanceID, taskID, retryIndex, state.path, state.query, {
          direction: "forward",
        });
        if (reqId !== navReqRef.current) return;
        setNavSearch(navStateFromForwardResponse(res, state.query, state.path, state.direction));
        return;
      }
      if (!state.atStart && state.backwardCursor) {
        const res = await client.searchFile(instanceID, taskID, retryIndex, state.path, state.query, {
          cursor: state.backwardCursor,
          direction: "backward",
        });
        if (reqId !== navReqRef.current) return;
        const pageAsc = [...(res.matches ?? [])].reverse();
        setNavSearch({
          ...state,
          matches: pageAsc.length > 0 ? [...pageAsc, ...state.matches] : state.matches,
          currentIndex: pageAsc.length > 0 ? pageAsc.length - 1 : state.currentIndex,
          backwardCursor: res.next_cursor || null,
          atStart: !res.next_cursor,
        });
        return;
      }
      // Wrap to the last match in the file (EOF).
      if (state.atEnd) {
        setNavSearch({ ...state, currentIndex: state.matches.length - 1 });
        return;
      }
      const res = await client.searchFile(instanceID, taskID, retryIndex, state.path, state.query, {
        direction: "backward",
      });
      if (reqId !== navReqRef.current) return;
      setNavSearch(navStateFromBackwardResponse(res, state.query, state.path, state.direction));
    } catch (e) {
      if (reqId !== navReqRef.current) return;
      const msg = (e as Error).message;
      if (msg.toLowerCase().includes("file changed")) {
        setNavSearch(null);
        setNavErr(null);
        setReloadTick((t) => t + 1);
      } else {
        setNavErr(msg);
      }
    } finally {
      if (reqId === navReqRef.current) setNavPageLoading(false);
    }
  };

  const selectEntry = (e: TreeEntry) => {
    clearSearch();
    setFilterMatches(false);
    setFollow(false);
    setPreview(null);
    setPreviewErr(null);
    if (e.kind === "symlink" && e.symlink_escapes) {
      setPreviewPath(null);
      setPreviewIsImage(false);
      setSymlinkInfo(e);
      return;
    }
    setSymlinkInfo(null);
    if (e.is_dir) {
      setPath(e.path);
      return;
    }
    const isImg = IMAGE_EXTS.has(extOf(e.name));
    setPreviewPath(e.path);
    setPreviewIsImage(isImg);
    if (!isImg) {
      setPreviewMode(e.kind === "log" || e.size > 256 * 1024 ? "tail" : "head");
    }
  };

  const query = debouncedQuery;
  const searching = query !== "";
  const canLoadMore = !!preview && textKind && (
    previewMode === "head" ? preview.endOffset < preview.size : preview.startOffset > 0
  );
  const loadMoreLabel = loadingMore
    ? "Loading…"
    : previewMode === "tail" ? "↑ Load more" : "Load more ↓";
  const binaryDateLabel = preview?.createdAt ? "created" : "modified";
  const binaryDateValue = preview?.createdAt || preview?.modTime;
  const previewTruncated = !!preview && (
    previewMode === "head" ? preview.endOffset < preview.size : preview.startOffset > 0
  );
  const navEnabled = textKind && !filterMatches && searching && !!navSearch && navSearch.matches.length > 0 &&
    !navLoading && !navPageLoading;
  const filteredSearching = textKind && filterMatches && searching;
  const unfilteredSearching = textKind && !filterMatches && searching;
  const showBaselinePreview = textKind && !!preview &&
    !filteredSearching && !(unfilteredSearching && !!currentMatch);
  const displayTruncated = unfilteredSearching && currentMatch && matchWindow
    ? matchWindow.preview.truncated
    : previewTruncated;
  const matchWindowTargetOffset = matchWindow && currentMatch
    ? (matchWindow.byteOffset === currentMatch.byte_offset
        ? matchWindow.aroundOffset
        : Math.max(0, currentMatch.byte_offset - matchWindow.preview.startOffset))
    : 0;

  return (
    <div class="split-panes">
      <div class="tree-pane">
        <div class="path">/{path}</div>
        {path && (
          <button
            class="secondary"
            onClick={() => { setPath(parentPath(path)); setSymlinkInfo(null); }}
            style={{ marginBottom: "6px" }}
          >
            ↑ up
          </button>
        )}
        {treeQ.error && <div class="degraded-msg">tree: {treeQ.error.message}</div>}
        <ul>
          {(treeQ.data?.entries ?? []).map((e) => (
            <li
              key={e.path}
              data-entry={e.name}
              class={[
                e.is_dir ? "dir" : "",
                e.kind === "symlink" ? "symlink" : "",
                e.kind === "symlink" && e.symlink_escapes ? "symlink-escape" : "",
              ].filter(Boolean).join(" ")}
              title={e.symlink_target ? `symlink → ${e.symlink_target}` : undefined}
              onClick={() => selectEntry(e)}
            >
              <span>{e.name}</span>
              {e.kind === "symlink" && (
                <span class="symlink-target">
                  → {e.symlink_target || "?"}
                  {e.symlink_escapes ? " (outside working root)" : ""}
                </span>
              )}
              {!e.is_dir && <span class="size">{e.size}b</span>}
            </li>
          ))}
        </ul>
      </div>
      <div class={`preview-pane${!previewIsImage && wrap ? " wrap" : ""}`}>
        <div class="toolbar">
          <span>{symlinkInfo ? symlinkInfo.path : (previewPath || "(select a file)")}</span>
          {!previewIsImage && !symlinkInfo && displayTruncated && <span class="truncated">truncated</span>}
          {!previewIsImage && !symlinkInfo && showBaselinePreview && preview && previewMode === "tail" && (
            <span class="preview-offset">byte {preview.startOffset}+</span>
          )}
          {previewIsImage ? (
            <button
              class="secondary small"
              disabled={!previewPath}
              onClick={() => setReloadTick((t) => t + 1)}
            >
              refresh
            </button>
          ) : (
            <>
              <button
                class="secondary small"
                disabled={!previewPath}
                onClick={() => setReloadTick((t) => t + 1)}
              >
                refresh
              </button>
              <button
                class={`secondary small${previewMode === "tail" ? " active" : ""}`}
                disabled={!previewPath}
                onClick={() => {
                  if (previewMode === "tail") {
                    setFollow(false);
                    setPreviewMode("head");
                  } else {
                    setPreviewMode("tail");
                  }
                }}
              >
                tail
              </button>
              <button
                class={`secondary small${follow ? " active" : ""}`}
                disabled={!previewPath}
                onClick={() => {
                  setPreviewMode("tail");
                  setFollow((v) => !v);
                }}
              >
                follow
              </button>
              <label style={{ fontSize: "11px" }}>
                <input
                  type="checkbox"
                  checked={wrap}
                  onChange={(e) => setWrap((e.target as HTMLInputElement).checked)}
                />{" "}
                wrap
              </label>
              {textKind && (
                <>
                  <div class="log-search-controls">
                    <div class="log-search-wrap">
                      <input
                        type="search"
                        class="log-search"
                        placeholder="search in file…"
                        aria-label="search log lines"
                        value={searchInput}
                        onInput={(e) => setSearchInput((e.target as HTMLInputElement).value)}
                      />
                      {searchInput !== "" && (
                        <button
                          type="button"
                          class="log-search-clear"
                          aria-label="clear search"
                          title="Clear search"
                          onClick={clearSearch}
                        >
                          ×
                        </button>
                      )}
                    </div>
                    <label class="log-filter-toggle">
                      <input
                        type="checkbox"
                        aria-label="filter"
                        checked={filterMatches}
                        onChange={(e) => setFilterMatches((e.target as HTMLInputElement).checked)}
                      />{" "}
                      filter
                    </label>
                  </div>
                  {filterMatches && searching && (
                    <span class="search-count">
                      {searchLoading
                        ? "searching…"
                        : search
                          ? `${search.matches.length}${search.nextCursor ? "+" : ""} lines`
                          : ""}
                    </span>
                  )}
                  {!filterMatches && (
                    <div class="log-search-nav" data-testid="log-search-nav">
                      <button
                        type="button"
                        class="secondary small"
                        aria-label="previous match"
                        title="Previous match"
                        disabled={!navEnabled}
                        onClick={() => void navigateMatch("prev")}
                      >
                        &lt;
                      </button>
                      <button
                        type="button"
                        class="secondary small"
                        aria-label="next match"
                        title="Next match"
                        disabled={!navEnabled}
                        onClick={() => void navigateMatch("next")}
                      >
                        &gt;
                      </button>
                      <button
                        type="button"
                        class={`secondary small${direction === "backward" ? " active" : ""}`}
                        aria-label="backwards"
                        aria-pressed={direction === "backward"}
                        disabled={!navEnabled}
                        onClick={() => setDirection((d) => d === "forward" ? "backward" : "forward")}
                      >
                        backwards
                      </button>
                      {currentMatch && (
                        <span class="search-match-line" data-testid="match-line-number">
                          line {currentMatch.line_number}
                        </span>
                      )}
                      {unfilteredSearching && navLoading && (
                        <span class="search-count">searching…</span>
                      )}
                      {unfilteredSearching && !navLoading && !navErr && navSearch && navSearch.matches.length === 0 && (
                        <span class="search-count" data-testid="search-no-matches">no matches</span>
                      )}
                    </div>
                  )}
                </>
              )}
            </>
          )}
        </div>
        <div class="preview-body" ref={previewPaneRef}>
          {symlinkInfo && (
            <div class="binary symlink-info" data-testid="symlink-info">
              <div>symlink: {symlinkInfo.path}</div>
              <div class="symlink-target">→ {symlinkInfo.symlink_target || "(unknown target)"}</div>
              {symlinkInfo.symlink_escapes && (
                <div>target is outside the working root; not followed</div>
              )}
            </div>
          )}
          {!symlinkInfo && previewIsImage && imageBlobURL && (
            <img
              src={imageBlobURL}
              alt={previewPath ?? ""}
              style={{ maxWidth: "100%", maxHeight: "100%", objectFit: "contain", display: "block", margin: "auto" }}
            />
          )}
          {!symlinkInfo && previewIsImage && !imageBlobURL && previewPath && (
            <div class="binary">loading image…</div>
          )}
          {!symlinkInfo && !previewIsImage && previewErr && (
            <div class="degraded-msg">preview: {previewErr.message}</div>
          )}
          {!symlinkInfo && !previewIsImage && previewLoading && !preview && (
            <div class="binary">loading…</div>
          )}
          {!symlinkInfo && !previewIsImage && preview && preview.kind === "binary" && (
            <div class="binary" data-testid="binary-info">
              <div>{preview.reason || "binary file"}</div>
              <div class="binary-meta" data-testid="binary-meta">
                <span>size: {preview.size} bytes</span>
                {binaryDateValue && (
                  <span>{binaryDateLabel}: {fmtTime(binaryDateValue)}</span>
                )}
              </div>
            </div>
          )}
          {!symlinkInfo && !previewIsImage && filteredSearching && (
            <>
              {searchLoading && <div class="binary">searching…</div>}
              {!searchLoading && searchErr && (
                <div class="degraded-msg">search: {searchErr}</div>
              )}
              {!searchLoading && !searchErr && search && (
                <>
                  {search.matches.length === 0 ? (
                    <div class="log-empty">no matching lines</div>
                  ) : (
                    <div class="log-lines" data-testid="log-search-results">
                      {search.matches.map((m, i) => (
                        <div class="log-line" key={`${m.line_number}-${i}`}>
                          <span class="line-no">{m.line_number}</span>
                          <span>
                            {highlightMatch(m.text, search.query)}
                            {m.truncated && <span class="line-truncated">… (truncated)</span>}
                          </span>
                        </div>
                      ))}
                    </div>
                  )}
                  {search.nextCursor && (
                    <button
                      class="secondary small load-more"
                      data-testid="load-more-matches"
                      disabled={loadingMatches}
                      onClick={() => void loadMoreMatches()}
                    >
                      {loadingMatches ? "Loading…" : "Load more matches"}
                    </button>
                  )}
                </>
              )}
            </>
          )}
          {!symlinkInfo && !previewIsImage && unfilteredSearching && (
            <>
              {navErr && <div class="degraded-msg">search: {navErr}</div>}
              {currentMatch && (
                <>
                  {matchWindowLoading && <div class="binary">loading match…</div>}
                  {!matchWindowLoading && matchWindowErr && (
                    <div class="degraded-msg">preview: {matchWindowErr.message}</div>
                  )}
                  {!matchWindowLoading && matchWindow && (
                    <pre data-testid="preview-content" class="log-match-window">
                      {highlightWindow(matchWindow.preview.content, matchWindow.query, matchWindowTargetOffset)}
                    </pre>
                  )}
                </>
              )}
            </>
          )}
          {!symlinkInfo && !previewIsImage && showBaselinePreview && preview && (
            <>
              {previewMode === "tail" && (
                canLoadMore ? (
                  <button
                    class="secondary small load-more"
                    data-testid="load-more"
                    disabled={loadingMore || follow}
                    onClick={() => void loadMorePreview()}
                  >
                    {loadMoreLabel}
                  </button>
                ) : preview.startOffset <= 0 ? (
                  <div class="preview-boundary" data-testid="start-of-file">start of file</div>
                ) : null
              )}
              <pre data-testid="preview-content">{preview.content}</pre>
              {previewMode === "head" && (
                canLoadMore ? (
                  <button
                    class="secondary small load-more"
                    data-testid="load-more"
                    disabled={loadingMore || follow}
                    onClick={() => void loadMorePreview()}
                  >
                    {loadMoreLabel}
                  </button>
                ) : preview.endOffset >= preview.size ? (
                  <div class="preview-boundary" data-testid="end-of-file">end of file</div>
                ) : null
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}

function highlightMatch(text: string, query: string): ComponentChildren {
  if (!query) return text;
  const lower = text.toLowerCase();
  const q = query.toLowerCase();
  const parts: ComponentChildren[] = [];
  let from = 0;
  let key = 0;
  while (from <= text.length) {
    const idx = lower.indexOf(q, from);
    if (idx < 0) break;
    if (idx > from) parts.push(text.slice(from, idx));
    parts.push(<mark key={key++}>{text.slice(idx, idx + query.length)}</mark>);
    from = idx + query.length;
    if (q.length === 0) break;
  }
  if (from < text.length) parts.push(text.slice(from));
  return parts;
}

function byteOffsetToStringIndex(text: string, byteOffset: number): number {
  if (byteOffset <= 0) return 0;
  let bytes = 0;
  let i = 0;
  while (i < text.length && bytes < byteOffset) {
    const code = text.codePointAt(i) ?? 0;
    const len = code <= 0x7f ? 1 : code <= 0x7ff ? 2 : code <= 0xffff ? 3 : 4;
    if (bytes + len > byteOffset) break;
    bytes += len;
    i += code > 0xffff ? 2 : 1;
  }
  return i;
}

function highlightWindow(text: string, query: string, aroundOffset: number): ComponentChildren {
  if (!query) return text;
  const lineStart = byteOffsetToStringIndex(text, aroundOffset);
  const nl = text.indexOf("\n", lineStart);
  const lineEnd = nl < 0 ? text.length : nl;
  const lower = text.toLowerCase();
  const q = query.toLowerCase();
  const parts: ComponentChildren[] = [];
  let from = 0;
  let key = 0;
  let currentMarked = false;
  while (from <= text.length) {
    const idx = lower.indexOf(q, from);
    if (idx < 0) break;
    if (idx > from) parts.push(text.slice(from, idx));
    const isCurrent = !currentMarked && idx >= lineStart && idx < lineEnd;
    if (isCurrent) currentMarked = true;
    parts.push(
      <mark key={key++} class={isCurrent ? "current-match" : undefined}>
        {text.slice(idx, idx + query.length)}
      </mark>
    );
    from = idx + query.length;
    if (q.length === 0) break;
  }
  if (from < text.length) parts.push(text.slice(from));
  return parts;
}

const IMAGE_EXTS = new Set([".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tiff", ".tif", ".svg"]);

function extOf(name: string): string {
  const i = name.lastIndexOf(".");
  return i >= 0 ? name.slice(i).toLowerCase() : "";
}

function parentPath(p: string): string {
  if (!p) return "";
  const i = p.lastIndexOf("/");
  if (i < 0) return "";
  return p.slice(0, i);
}
