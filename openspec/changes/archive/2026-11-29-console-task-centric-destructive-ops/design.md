# Design

## Context

The console gateway (`internal/console`) relays a slice of the upstream `veriprocd` REST API to the
Preact frontend (`webapp/`). Today the dashboard pipeline is:

```
veriprocd stations.Summary        → run-derived slot occupants (kind, task_id, retry_index),
  capped at the console-requested     pools: running | completed | queued | failed
  slot_count (= ui.visible_slot_count,
  default 12)
console gateway                    → injectRunlessFailed (failed tasks with no run),
                                      ExpandStationRow (hidden-run suppression, pool sort,
                                      truncate to visible slots, pad, overflow badge)
frontend StationRow.tsx           → 12 boxes + context menus
```

Because occupants are runs, a retried task occupies several boxes. Upstream already exposes
everything destructive this change needs: `DELETE /api/v1/tasks/{task_id}` and
`DELETE /api/v1/runs/{run_id}` with `dry_run=true` / `cascade=` query flags returning a cleaner
`Report` (counts per table, task/run IDs, working roots, filesystem errors), and per-run
`POST /api/v1/runs/{run_id}/cancel`. The gateway relays mutations under the stable console identity
(`task_id` + `retry_index`), resolving `run_id` via `ResolveRunByTaskAndRetry`. See `proposal.md` for
motivation.

## Goals / Non-Goals

Goals (design-level):

- Keep the entire change inside the console layer (gateway + webapp); no `veriprocd`, CLI, store, or
  schema changes.
- Reuse the existing dry-run→confirm deletion pattern of the CLI inside a web dialog.
- Make slot occupancy task-centric without changing the upstream summary contract.

Non-Goals:

- Cascade deletion in the console (non-cascade only; the CLI keeps the full surface).
- Upstream batch endpoints (no `POST /stations/{id}/cancel` in `veriprocd`).
- Changing counters (interval counters stay run-based), hidden-run keys, or the dashboard JSON field
  names.
- Permissions model changes: existing operator-vs-viewer enforcement applies as-is.

## Decisions

### D1: Deduplicate console-side with an oversized upstream fetch cap

`ExpandStationRow` deduplicates occupants to one per task (latest run by `retry_index`, tie-break
`terminal_at`/`created_at` descending) before pool assembly, truncation, and padding. To prevent
run-level crowding before the gateway ever sees the occupants, the gateway requests an upstream
`slot_count` strictly larger than `ui.visible_slot_count`.

- Chosen fetch cap: `max(ui.visible_slot_count, 100)` — comfortably above realistic task counts per
  station while bounded; runs page upstream is 200 so the summary honors caps up to that.
- Alternatives considered:
  - *Deduplicate in `veriprocd` summaryForStation*: cleaner cap semantics, but changes the upstream
    summary API behavior, drags the `api` capability into the change, and duplicates presentation
    policy server-side. Rejected to keep the change console-scoped.
  - *Fetch cap = multiple of visible count*: heuristic with the same failure mode at higher retry
    counts; a flat floor is simpler to reason about and configure.
- The fetch cap is a gateway constant, not a new config key (config surface stays minimal); the
  visible slot count rendered remains `ui.visible_slot_count`.
- `injectRunlessFailed` runs before deduplication and emits at most one synthetic slot per task, so
  it composes naturally; a task that already has runs is never re-injected (existing `knownTasks`
  check) — but the synthetic slot for a no-run task is now also subject to dedup by construction.
- Overflow and `counts` stay as computed today, now over deduplicated occupants.

### D2: Box menu semantics under deduplication

The surviving slot keeps the latest run's `task_id`/`retry_index`, so existing box actions (cancel,
hide, push, open task page) keep working unchanged and act on the latest run. "Delete task…" is
added to the menu, gated on all-runs-terminal (D4). Retry already targets the task.

### D3: Cancel-all loops per-run at the gateway

`POST /api/console/instances/{instance_id}/stations/{station_id}/cancel-all`:

1. Lists the station's runs via the existing upstream run list (`GET /api/v1/runs?station_id=...`,
   following `next_cursor` pages), or per-state queries for the non-terminal public states —
   implementation detail; paging the full list and filtering client-side is the default.
2. Filters to non-terminal runs (`running`, `finalizing`, `ready`, `dispatched`, `pending` — i.e.
  public states other than `complete`/`failed`/`cancelled`).
3. Issues `CancelRun(run_id)` per run sequentially.
4. Returns `{cancelled, skipped, failed}` arrays with per-run task/retry identity and error strings;
   HTTP 200 whenever the sweep itself ran, even with per-run failures. A run that turns terminal
   between listing and cancelling (upstream 409) is reported as skipped.
5. Writes one audit entry (`action: cancel_all`) with counts; does not touch pause state.

- Alternative: one batched upstream endpoint (`POST /api/v1/stations/{id}/cancel`) — rejected for
  this change (see Non-Goals) because station run counts are bounded by slot policy and the operator
  pauses the station first anyway; revisit if sweeps become latency-sensitive.
- Frontend: station context menu item visible only when the station has non-terminal work
  (`running_count + queued_count > 0`, both already in the row payload), followed by a dashboard
  refresh. No confirmation dialog: cancellation is reversible (retry exists) and the user asked for
  the action to be direct.

### D4: Delete relays and the confirmation dialog

Two new routes, both keyed by the stable console identity:

- `DELETE /api/console/instances/{instance_id}/tasks/{task_id}` → upstream
  `DELETE /api/v1/tasks/{task_id}`.
- `DELETE /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}` → resolve
  `run_id` via `ResolveRunByTaskAndRetry`, then upstream `DELETE /api/v1/runs/{run_id}`.

Both pass through `dry_run` from the query; the gateway never passes `cascade` (hard-wired
non-cascade). The response is the upstream cleaner `Report` JSON relayed verbatim, so one wire type
serves preview and execution. Audit entries: `action: delete_task` / `delete_run` (plus `dry_run`
status for previews is unnecessary — only executed deletions are audited, matching the CLI's
non-logging of previews).

Frontend: one reusable `DeleteDialog` component (same family as `SubmitDialog` /
`PushDownstreamDialog`):

- Props: title, targets description, `fetchPreview()` (issues the dry-run relay), `onConfirm()`
  (issues the real relay), `onDone()`.
- Renders the report as the CLI does: counts table, task/run IDs, working-root paths, filesystem
  errors — abbreviated lists with counts when long.
- Multi-target (delete selected): the frontend issues one dry-run per selected run and merges
  reports client-side (summing counts, concatenating IDs/paths — the same merge the CLI's
  `mergeReports` performs), then loops the real deletions sequentially, surfacing per-target
  failures.
- Confirm button stays disabled until the preview loads; preview load failure shows the error with
  a dismiss option.

Cancel-then-delete of non-terminal targets: the upstream cleaner would happily purge a run that is
still executing, orphaning its executor job mid-flight. Delete is therefore offered regardless of
run state, but when the target run (or, for task delete, any run of the task) is non-terminal, the
relay first requests cancellation through the existing cancel endpoint, then polls the run state
until every affected run reaches a terminal state within a bounded wait (gateway constants:
2-minute window, 2-second poll interval), and only then issues the deletion. If the window expires
or cancellation is refused, the relay returns a conflict error and nothing is deleted for that
target — the operator can retry once the run settles. This orchestration lives in the gateway,
not the frontend, so single and batch deletions behave identically and the flow stays auditable
(the audit entry notes that cancellation was requested). Alternative considered: frontend-driven
orchestration (cancel → poll → delete from the dialog) — rejected because closing the tab mid-flow
leaves the target cancelled-but-not-deleted and the batch path would duplicate sweep logic; also
the gateway already owns the analogous cancel-all loop (D3).

- Task-page delete task success → navigate to the station page when the task payload carries
  `station_id` (it does), else the dashboard.

### D5: Station page select mode is frontend-only state

`StationPage` gains a `selectMode` boolean; when on: a checkbox column, per-row state in a
`Set<string>` of run IDs, header actions "select all"/"unselect all" (current page only), and a
distinct button group "cancel selected" / "delete selected". Cancel selected loops the existing
per-run cancel client method over selected non-terminal runs; delete selected opens the aggregated
`DeleteDialog` (D4). Selections do not persist across pages or refreshes — selection is a screen
concept per the requirement ("choose all on the screen").

### D6: CLI station sweep reuses the per-run cancel endpoint

`veriproc cancel --station STATION_ID [--reason TEXT] [--yes]` follows the same thin-client loop as
the console cancel-all (D3): pull the station's runs through the run-list API with the existing
`--station` → `station_id` filter mapping and `next_cursor` pagination, filter non-terminal states
client-side, and issue one per-run cancellation per run. The CLI gets `run_id` directly from the
run-list response, so no task/retry resolution step is needed (unlike the console's
stable-identity relays). `--reason` passes through into every request body exactly as the
single-run form does today — the upstream handler currently ignores the body, and pass-through
keeps that contract unchanged while positioning reason support server-side later. Per-run failures
do not abort the sweep; the exit code reflects the worst per-run outcome under the existing
exit-code model (indeterminate runs map to exit 8).

Confirmation (both forms): the unconditional `--yes` requirement is replaced with the interactive
policy the cli spec already targets and the delete command demonstrates — when stdin is a
character device (`os.Stdin.Stat()` mode check), prompt y/N via the existing `confirm()` helper,
identifying the run reference (state captured from the resolution lookup when available) or the
sweep's station and non-terminal run count (the sweep lists runs before prompting — reads are
free of side effects, matching delete's preview-then-confirm flow); decline or EOF → `aborted` on
stderr, no request issued, exit 0. Non-interactive without `--yes` keeps the current usage error.
This is a behavior change for scripted single-run use only in that a terminal now prompts instead
of erroring — scripts without a terminal see identical behavior.

Alternatives considered: a station-scoped batch endpoint upstream — rejected for the same reasons
as D3; routing the CLI through the console gateway's cancel-all route — rejected because the CLI
is a thin client of `veriprocd` with no console dependency.

## Risks / Trade-offs

- [A station with >100 visible task occupants truncates before other stations' context] → the fetch
  cap floor (100) is the documented bound; raise it or introduce a config key only if a real
  deployment hits it (upstream run page is 200 anyway).
- [Cancel-all races: runs created after the sweep lists runs are not cancelled] → documented
  best-effort semantics; the operator's pause-first workflow closes the window; per-run outcomes
  make misses visible.
- [Sequential per-run cancel latency on large stations] → bounded by slot policy and acceptable for
  an operator-triggered action; revisit with a batched upstream endpoint if needed.
- [Dry-run preview can drift from the executed deletion (state changes between calls)] → same
  window as the CLI; acceptable and documented by the dialog copy ("preview").
- [Confirmed delete of a non-terminal target blocks up to the cancel wait window (long HTTP
  request)] → bounded gateway constant; the dialog shows a busy/cancelling state while in flight;
  per-target conflicts surface after the window so the operator can retry.
- [Race: executor still writing after terminal state is observed] → terminal state is upstream's
  authoritative signal that execution stopped; accepted, the same guarantee the CLI's manual
  cancel-then-delete flow relies on.
- [Deleting a run while another console tab shows it] → existing polling pages will surface the
  404/error on next refresh; no extra invalidation channel is added.
- [Task-centric overflow badge changes meaning (tasks, not runs)] → intended; spec updated; counters
  remain run-based, which the spec already permits and documents.

## Migration Plan

All changes are additive to the console layer and deploy with the normal console gateway + webapp
build. Rollback is redeploying the previous images; no data, schema, or upstream migration. The
dashboard response shape is unchanged (same fields, deduplicated entries), so an older webapp
against a newer gateway (or vice versa during rollout) degrades gracefully — mixed-version pairs
only lose the new buttons/routes, never break existing rendering.

## Open Questions

- None blocking. The fetch-cap constant (100), select-mode UX details, and dialog copy can be tuned
  during implementation without spec or approach changes.
