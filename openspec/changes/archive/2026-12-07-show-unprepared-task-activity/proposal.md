# Proposal

## Why

Paused-station admission now correctly holds accepted tasks before they have a
run, but the operator console still derives visible occupancy from run records.
A station can therefore report queued work while rendering no task boxes, and
the station activity page hides both held work and tasks that failed before a
run could be created. During the EUcent v3 gaps investigation, 15 MAP-L2 tasks
showed only as a queue count while paused; after unpause, the three prepared
runs appeared but twelve preparation failures remained absent from station
activity.

This follow-up makes the existing task records visible at the points where
operators already look for queued and failed work, without changing admission
behavior or manufacturing synthetic runs.

## What Changes

- Station summaries SHALL include accepted tasks that have no run as task-only
  queued occupants, with `task_id` and `state=accepted` but no `run_id` or
  `retry_index`. Existing `queued_count` semantics are preserved.
- Task-only queued occupants SHALL survive summary truncation and console
  deduplication/ordering so current and held work is not crowded out by
  completed history.
- The console station activity response SHALL include tasks that have never had
  a run, including accepted tasks and tasks that failed during preparation.
  Run pagination, sorting, and cursor behavior remain run-based.
- The station activity page SHALL render task-only queued and failed records in
  dedicated sections above the run table, including failure summaries where
  available. Unpause remains the action that releases queued tasks.
- Task-only rows SHALL only offer valid task-level actions. They MUST NOT issue
  run-scoped cancel, log, working-root, or navigation operations with a
  fabricated run identity.
- Dashboard slot rendering SHALL continue to give a real run precedence over a
  task-only occupant if both are observed during a refresh.
- Failure counters remain execution/run-based. The change adds task-level
  visibility for failures before run creation; it does not silently redefine
  existing metrics.
- No new persistence schema, task state, executor contract, CLI command, or
  admission/wake-up mechanism is introduced.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `api`: extend the station summary contract so queued occupants may represent
  accepted tasks that have no run yet, while runs retain stable
  `(task_id, retry_index)` identity.
- `console`: require task-backed queued occupancy in station rows and
  task-only queued/failed records in station activity, with valid actions and
  unambiguous no-run presentation.

## Impact

- **REST API:** additive station-summary occupant shape for task-only queued
  work. Existing run-backed fields and queued counts remain compatible.
- **Console gateway:** expose task-only activity through the existing station
  runs response; use existing upstream task listing with
  `latest_retry_index == null` to distinguish tasks that have never had a run.
  Console dashboard handling of runless failures remains supported.
- **Web console:** update dashboard task boxes and station activity rendering,
  row actions, empty states, and task links. Run selection/batch operations
  remain restricted to real runs.
- **CLI and executor:** unchanged.
- **Persistence:** no migration. Existing task and run records are reused; no
  synthetic run rows are created.
- **Deployment:** local image rebuild and rollout to the e2e-vp EUcent v3 gaps
  and EUcent 3.0 instances after backend, frontend, OpenSpec, and live
  verification.