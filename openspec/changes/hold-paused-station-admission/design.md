# Design

## Context

See `proposal.md` for the operational failure motivating this change.

`Dispatcher.Tick` currently admits accepted tasks with no run before it performs the pause-aware dispatch pass. Admission uses `TaskRepo.List` with `state = accepted`, `latest_retry_index IS NULL`, and a limit of 100, then calls `PrepareRun` for each item. Fatal preparation errors transition the task to `failed`. Pause is checked only later by `dispatchReady`, which batch-resolves paused stations and skips their `ready` runs.

The durable data needed for an admission barrier already exists: `tasks.destination_station_id`, `station_controls.paused`, and the existing no-run marker on tasks. Accepted no-run tasks are already included in the station summary's queued count. No API route, task-state, executor, or schema change is needed.

## Goals / Non-Goals

**Goals:**

- Prevent new preparation for accepted no-run tasks whose destination station is paused when admission observes the pause.
- Keep held work durable, queryable, and visibly queued, and make it automatically admissible after unpause.
- Preserve admission progress for unpaused stations regardless of how much paused work exists.
- Preserve existing dispatch gating for prepared runs and existing polling/finalization of active runs.

**Non-Goals:**

- Adding a `held` task state, a hold table, or a new public API operation.
- Cancelling or undoing preparation that is already in flight when pause is requested.
- Changing missing-input behavior for admitted non-join tasks, or introducing an input-readiness barrier.
- Stopping upstream finalization from recording downstream tasks and provenance.
- Changing station summary counters, CLI/console contracts, or executor implementations.

## Decisions

### Enforce the hold in dispatcher admission

The admission pass will request only accepted no-run tasks whose destination station is not paused. Pause handlers will not iterate over existing tasks or rewrite their state. This keeps one authoritative enforcement point for work that already exists, work arriving later, and work surviving a daemon restart.

An alternative was to add a durable `held` state and transition tasks on pause/unpause or downstream creation. That would require state-machine, migration, API, and UI changes, plus reconciliation for tasks created while paused. The existing `accepted` plus `latest_retry_index IS NULL` representation already has exactly the required lifecycle meaning.

### Exclude paused destinations in the store query before the limit

Extend the task-list filtering with an opt-in paused-destination exclusion used by dispatcher admission. The query will use a `NOT EXISTS` predicate against `station_controls` keyed by `tasks.destination_station_id`; a missing control row continues to mean unpaused.

This predicate must be applied before `LIMIT`, not by fetching a page and skipping paused tasks in Go. If the oldest 100 accepted tasks all belong to paused stations, post-filtering would return no admissible work even though another station may have eligible tasks beyond that page. Keeping the filter in SQL also avoids returning routing payloads for tasks that cannot be admitted and lets the existing idle backoff work when only paused work remains.

The zero value of the new filter preserves existing behavior for other task-list callers. Alternatives considered were a dispatcher-side paused-set filter after pagination, per-station admission queries, and an unbounded candidate scan. These respectively reintroduce starvation, add query fan-out, or increase dispatcher cost.

### Retain the dispatch pause gate as a second barrier

`dispatchReady` remains unchanged. It protects runs prepared before the pause, runs whose preparation overlaps the pause request, retries that become ready by other paths, and any future admission path that might miss the admission filter. Admission control and dispatch control therefore answer different questions: whether preparation may start, and whether a prepared run may execute.

### Keep pause/resume lifecycle semantics unchanged

A task skipped by admission stays `accepted` with no run. Its `failure_summary` is not set, and no working root or manifest is created. On unpause, the same task is selected normally and preparation resolves inputs at that time; pause does not freeze an input snapshot.

There is no strong realtime guarantee for work already inside `PrepareRun` when a pause arrives. That preparation may finish and leave a `ready` run, which the dispatch gate will hold, or it may take an existing failure path. The deterministic guarantee applies once the pause is persisted and observed by an admission pass: no new preparation is started for that destination. Adding a cross-operation lock or an undo protocol for in-flight preparation would add substantial complexity without changing the operator-visible execution hold.

### Leave observability and client contracts intact

Held tasks remain visible through task listing in `accepted` and through `queued_count`, because station summaries already count accepted no-run tasks independently of pause state. No synthetic slot, run, failure, or new status field is introduced. Metrics derived solely from run records continue to describe executions, not admission holds.

## Risks / Trade-offs

- [Clients may rely on preparing work while paused] → This is an intentional contract change; held tasks stay queued and resume only via the existing unpause operation.
- [A pause racing an in-flight preparation does not roll it back] → The dispatch gate prevents execution of a successfully prepared run; the admission guarantee applies to subsequent passes.
- [Inputs may appear, disappear, or change while work waits] → Preparation occurs only after release and uses the input set available then; pause does not freeze data.
- [Unpause discovery inherits dispatcher idle backoff] → Release can take up to the bounded idle interval (5 seconds by default), consistent with existing dispatcher cadence and without adding a wake-up channel.
- [Paused work could starve other stations] → Filter paused destinations before applying the query limit and test with enough paused tasks to fill the batch.
- [Rollback restores old behavior and may prepare held tasks while paused] → Release or explicitly account for held work before rollback, and call out the behavior change in release notes.

## Migration Plan

Deploy the new daemon binary; no database migration or configuration change is required. On startup and each admission pass, accepted no-run tasks on currently paused stations automatically remain held. Existing `ready` and active runs retain their current behavior, while previously failed tasks remain terminal and are not revived.

Rollback is binary-only. Operators must be aware that an older daemon will resume preparing accepted tasks on paused stations, so held work should first be released intentionally or accounted for before rollback. After deployment or rollback, verify station summaries show held work as queued and confirm that unpause releases it.