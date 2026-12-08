# Tasks

## 1. Upstream Station Summary

- [x] 1.1 Emit accepted tasks with no latest retry as `queued` task-only occupants and keep `queued_count` deduplicated; verify with a station-summary test that the occupant has task ID/state but no run ID, retry index, or terminal timestamp.
- [x] 1.2 Prioritize running, queued, accepted task-only, and failed occupants ahead of completed history before applying the summary cap; verify with a small-cap test containing held work and many completed runs.
- [x] 1.3 Relax HTTP API slot validation/serialization so task-only queued occupants are accepted without a retry index while run-backed identity remains required; verify the paused-station API test sees the held task and existing run-backed identity tests still pass.
- [x] 1.4 Update the as-built API station-summary documentation for task-only occupancy, queue counting, and unchanged run-based counters; verify the documented JSON fields match handler tests.

## 2. Console Gateway Activity

- [x] 2.1 Add a typed task-only collection to station activity responses for accepted/failed tasks with no latest retry, retaining creation metadata and failure summary; verify handler tests include both states and exclude run-backed tasks.
- [x] 2.2 Make task-only enrichment best-effort, honor a matching run-state filter, and preserve run cursor pagination and sorting; verify tests for task-query failure, `state=running`, cursor passthrough, and next-page behavior.
- [x] 2.3 Verify dashboard deduplication keeps queued task-only occupants and lets a real run supersede task-only or synthetic failed occupancy; verify focused dashboard tests with a small visible slot cap.
- [x] 2.4 Update the as-built console/API documentation for the station activity response; verify its field names and best-effort behavior match the implementation.

## 3. Dashboard Rendering

- [x] 3.1 Treat absent `run_id` and `retry_index` as the no-run discriminator for dashboard slots and render a held task as a neutral queued box without `r0`; verify `StationRow` tests for the label, task-only navigation, and a real r0 without `run_id`.
- [x] 3.2 Suppress cancel and other run-scoped actions for task-only queued boxes while preserving open/delete, failed-task retry/delete, and task-only hide acknowledgment; verify context-menu tests assert no fabricated run endpoint is called.
- [x] 3.3 Update existing run-slot test fixtures with realistic run IDs and add dedicated task-only fixtures; verify both `retry_index=0` real runs and task-only boxes render correctly.

## 4. Station Activity Rendering

- [x] 4.1 Render accepted task-only records in a "Queued — no run yet" section with task links and no run formatting; verify a paused-station component test shows the held task even when the run list is empty.
- [x] 4.2 Render failed task-only records in a "Failed before run creation" section with failure summaries; verify a preparation-failure component test exposes the missing-input reason.
- [x] 4.3 Make station empty state and select-mode behavior account for task-only records correctly: task activity prevents a false empty state, while select-all/batch operations target only real runs; verify component tests cover both behaviors.
- [x] 4.4 Implement task-only row actions: open/delete accepted tasks and open/retry/delete failed tasks, with no run-scoped calls; verify action tests for both states and for successfully retrying a failed no-run task.

## 5. Integrated Verification

- [x] 5.1 Run formatting/static checks plus `go test ./...` and fix regressions; verify all Go tests pass from the final tree.
- [x] 5.2 Run `npm test` and `npm run build` in `webapp`; verify all frontend tests and the production bundle pass.
- [x] 5.3 Run `openspec validate show-unprepared-task-activity --strict` and `openspec validate --specs`; verify both the delta and current specs pass before syncing main specs. Also verified with CI-generation CLI 2.3.0 via `openspec validate --all --strict`.
- [x] 5.4 Build the local `docker.io/gobobr/veriproc:latest` and `docker.io/gobobr/veriproc-console:latest` images from the tested tree; verify image IDs and embedded version/labels without pushing. Built daemon `sha256:3622f516…` and console `sha256:e7fabbf6…`, embedded version `0.7.0`, commit `cd93dd1`, build date `2026-12-07T22:10:16Z`.
- [x] 5.5 Recreate e2e-vp services `veriprocd-eucent-v3gap`, `veriprocd-eucent-3.0`, and `veriproc-console`; verify all containers are healthy and APIs/frontends use the new local image IDs. All three containers are up; daemon health for 8085 and 8082 reports `0.7.0/cd93dd1`; console info reports the console build and both target upstream versions.
- [x] 5.6 Verify deployed behavior for accepted/held and failed/no-run tasks, including station activity failure summaries and valid task-only actions; record the observed task IDs and responses before authorizing any commit or push.
  - eucent-v3.0 task `ghgmrg-20250703T111539000-d4e4fd`: paused summary had `queued_count: 1`; dashboard/summary slot was `queued`/`accepted` with no `run_id` or `retry_index`; station activity returned it separately with no run items. The browser opened only `#/instances/eucent-v3.0/tasks/ghgmrg-20250703T111539000-d4e4fd`, never `/runs/0`.
  - v3gaps accepted held tasks `ghgfoc-20250703T111539000-d7018a`, `ghgrem-20250703T111539000-682967`, and `ghgfup-20250703T111539000-8b00d0` appeared as queued no-run occupancy before later admission advanced them.
  - Controlled v3gaps no-run failure fixture `map-l2-20000101T000000000-6a0809`: upstream task had `latest_retry_index: null`, zero runs, and a `failure_summary` naming missing `MAP_1C_RAD______`; console dashboard box and station activity omitted both run identities while exposing the reason. The summary also showed explicit `retry_index: 0` for real task `map-l2-20250703T110939000-4322d3`.
  - Task-only hide returned `{"hidden":true,"task_id":"map-l2-20000101T000000000-6a0809","task_only":true}`, stored reserved retry `-1`, and removed only dashboard visibility; station activity/history remained. The fixture and its local acknowledgment were then removed.

## Workflow follow-up

- After deployed verification and any requested source-control action, sync final delta behavior into main specs and archive the change.