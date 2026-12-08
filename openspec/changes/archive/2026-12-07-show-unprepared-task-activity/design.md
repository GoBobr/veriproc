# Design

## Context

Station summaries already count accepted tasks with no run in `queued_count`, but their occupants are built only from run records. The console dashboard renders occupants, so the scalar count and visible boxes diverge. The station activity endpoint proxies only runs, while the dashboard has a separate best-effort enrichment that synthesizes failed dashboard boxes for tasks with no run.

The follow-up reuses those existing records and query paths. It does not alter dispatcher admission, run preparation, or persistence. See `proposal.md` for the incident and motivation.

## Goals / Non-Goals

**Goals:**
- Make accepted tasks without runs authoritative queued occupants in station summaries.
- Keep current queued occupancy ahead of historical completed occupants when a slot cap is applied.
- Expose accepted and failed task-only records through station activity without changing run pagination.
- Render task-only records with accurate no-run language, failure detail, and valid actions.
- Preserve console deduplication, hidden-run behavior, authorization, and existing response compatibility.

**Non-Goals:**
- Waiting for mandatory inputs or changing when admission/preparation occurs.
- Creating placeholder runs, working roots, or a new task state.
- Redefining success/failure counters or scheduler metrics; they remain run-based.
- Adding task-only records to run cursor pagination, run sorting, or run batch selection.
- Generalizing task-only activity to cancelled-no-run or arbitrary task states beyond accepted and failed.

## Decisions

### Accepted task occupancy belongs in the upstream summary

`summaryForStation` already fetches accepted tasks to compute `queued_count`. Reuse that page to emit task-only queued occupants with `kind=queued`, `task_id`, and `state=accepted`, leaving `run_id`, `retry_index`, and `terminal_at` empty. The existing `!LatestRetryIndex.Valid` predicate is the no-run discriminator.

The summary slot append order becomes running, queued runs, accepted task-only, failed, then completed. The console continues to apply its own presentation order after receiving the oversized summary. Putting current queued and failed work before completed history ensures that the upstream cap cannot hide held work behind historical successes. Within each pool, continue deterministic task-ID ordering.

This was chosen over adding another accepted-task query in the console. The summary becomes the authoritative source for queued occupancy and `queued_count`, and non-console summary consumers gain the same visibility. The alternative of generalizing `injectRunlessFailed` would be smaller but would leave the queue count and occupancy sourced independently.

### Extend the existing station activity response

Keep the existing station runs endpoint and its run cursor contract. Add a separate `task_only` collection to `RunsListResponse`; each item contains `task_id`, `state`, `created_at`, optional `start`/`end`, and `failure_summary` when present. The gateway obtains accepted and failed task lists from the existing upstream task-list endpoint and retains only records with no `latest_retry_index`.

Task-list enrichment is best-effort and bounded consistently with existing console task-list usage. It must not fail the run-backed response. If a run-state filter is active, task-only records are included only when their state matches that filter; a filter such as `running` suppresses them. The upstream task cursor is not exposed by this change because the console collection is a bounded side view, not a second general-purpose task browser.

A new first-class activity endpoint and unified task/run cursor were rejected for this iteration: they would add API and pagination complexity without improving the held-work and preparation-failure cases being addressed.

### Render task-only records outside the run table

The station page renders accepted task-only records in a "Queued — no run yet" section and failed records in a "Failed before run creation" section above the run table. Failed rows expose `failure_summary`. The empty state considers both runs and task-only records.

This avoids injecting fake `StationRun` rows into run sorting, selection, and pagination. Task-only sections remain available while changing run pages. Run-page controls, select-all, batch cancel, and batch delete operate only on real runs.

### Use explicit run-identity presence as the UI no-run discriminator

A run-backed summary occupant carries `retry_index`, including an explicit zero for r0; it may omit the internal `run_id`. A task-only occupant omits both `run_id` and `retry_index`. The console models this presence explicitly so a real r0 without a `run_id` is still run-backed, while a task-only record cannot be confused with Go's integer zero value. For compatibility with older upstreams, a non-empty `run_id` also establishes run identity even if `retry_index` was omitted.

A real run supersedes a task-only occupant during deduplication regardless of observation order. Task-only boxes and rows link with the task-only route. They never display `r0`, and actions follow this matrix:

- accepted/no-run: open task and delete task;
- failed/no-run: open task, retry task, delete task, and console-local hide acknowledgment;
- any task-only record: no cancel, logs, run files, working root, or run navigation.

Hide uses a dedicated task-only acknowledgment endpoint and a reserved console-local key, never a fabricated run retry. Dashboard failed/no-run injection remains in the console because upstream failure counters and occupants remain run-derived for execution history. It deduplicates against real run-backed occupants as before.

## Risks / Trade-offs

- [Task-side collections are bounded] → Use the existing 200-item task query bound, keep the collections independent of run pagination, and make their best-effort behavior explicit. Revisit an upstream unprepared filter if larger complete sets are required.
- [Completed slots move behind active/failure occupants upstream] → Console ordering still places visible completed boxes in its established order after the enlarged summary is received; only truncated upstream capacity prioritizes current work.
- [A task briefly appears in both task-only and run-backed form] → Deduplicate by task and prefer the real run, with regression tests for accepted and failed synthetic occupants.
- [Task-only failure boxes differ from run-based failure counters] → Preserve documented run-based counters and expose the task failure summary in the row/box context; do not silently change metrics.
- [UI fixtures may assume every slot has a run] → Add realistic run IDs to run fixtures and dedicated task-only fixtures before changing behavior.

## Migration Plan

1. Land and test the backend, webapp, spec, and as-built documentation changes without committing or pushing.
2. Run Go tests, webapp tests, and strict OpenSpec validation.
3. Build `docker.io/gobobr/veriproc:latest` locally from the tested tree and verify its version metadata.
4. Recreate the EUcent v3 gaps and EUcent 3.0 e2e-vp daemon services with the new image.
5. Verify a paused station with accepted no-run tasks shows queued boxes in both dashboard and station activity, then verify runless failures expose their task-level failure summary after admission.
6. Commit/push only after those checks, if requested.

Rollback is image-only: redeploy the previous daemon/console image. No database migration or configuration rollback is required. The underlying task and run records remain unchanged.