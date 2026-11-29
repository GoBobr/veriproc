# Tasks

## 1. Gateway: task-centric dashboard deduplication

- [x] 1.1 In `internal/console/dashboard.go`, deduplicate `ExpandStationRow` occupants to one per
  task (latest run by `retry_index`, tie-break latest terminal/creation time) before pool assembly,
  and make the overflow count task-based; verify with new `dashboard_test.go` table-driven cases:
  retried task occupies one box showing the latest run's kind, older runs never shown, synthetic
  runless-failed tasks unaffected, hidden latest run hides the box
- [x] 1.2 In `internal/console/gateway.go`, raise the upstream `slot_count` request for station
  summaries to `max(ui.visible_slot_count, 100)` (constant fetch cap) while `ExpandStationRow`
  still truncates to `ui.visible_slot_count`; verify via a `handlers_test.go` / `relay_test.go`
  fake-upstream assertion that `slot_count` exceeds `visible_slot_count` and that a station with
  more runs than the visible count still renders other tasks' boxes
- [x] 1.3 Run `go test ./internal/console/...` and confirm the full console suite passes

## 2. Gateway: delete relays

- [x] 2.1 Add `DeleteTask` and `DeleteRun` client methods to `internal/console/upstream.go` calling
  `DELETE /api/v1/tasks/{task_id}` and `DELETE /api/v1/runs/{run_id}` with `dry_run` query pass-
  through and cascade never set; return the report map verbatim; verify with `relay_test.go`
  fake-upstream cases for dry-run passthrough and non-cascade wiring
- [x] 2.2 Add handlers and routes in `internal/console/handlers.go` + `router.go`:
  `DELETE /api/console/instances/{instance_id}/tasks/{task_id}` and
  `DELETE /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}` (run route
  resolves `run_id` via `ResolveRunByTaskAndRetry`); write `delete_task` / `delete_run` audit
  entries on executed deletions only; reject non-operator requests like other mutating routes;
  verify with `handlers_test.go`: operator 200 relay, viewer 403, unknown instance 404, missing
  run 404, dry-run reports relayed untouched
- [x] 2.3 Implement cancel-then-delete orchestration in the delete relays: when the target run (or,
  for task delete, any run of the task via `ListTaskRuns`) is non-terminal, request cancellation
  through the existing cancel endpoint, poll run state until terminal within the bounded wait
  window (gateway constants), then delete; on refused cancellation or window expiry return a
  conflict error without deleting; surface `cancellation requested` in the audit entry; verify with
  `handlers_test.go` fake-upstream cases: non-terminal run is cancelled then deleted, non-terminal
  task cancels all its non-terminal runs first, window expiry deletes nothing and returns 409,
  refused cancellation surfaces the upstream reason
- [x] 2.4 Run `go test ./internal/console/...` and confirm the full console suite passes

## 3. Gateway: station cancel-all

- [x] 3.1 Implement `POST /api/console/instances/{instance_id}/stations/{station_id}/cancel-all` in
  `handlers.go` + `router.go`: page through upstream `GET /api/v1/runs?station_id=...`, filter to
  non-terminal runs, issue per-run `CancelRun` sequentially, return
  `{cancelled, skipped, failed}` with per-run task/retry identity and error reasons (terminal race
  → skipped), treat upstream 409 as skip; verify with fake-upstream `handlers_test.go` cases:
  mixed-state station cancels only non-terminal runs, per-run failure surfaces in `failed`,
  pause state never modified, one audit entry with counts
- [x] 3.2 Run `go test ./internal/console/...` and confirm the full console suite passes
## 4. CLI: station cancel sweep

- [x] 4.1 Extend `cmdCancel` in `cmd/veriproc/main.go` with `--station STATION_ID`: when given (and
  no run reference), sweep the station's runs via `GET /api/v1/runs?station_id=...` following
  `next_cursor` pagination, skip terminal states (`complete`, `failed`, `cancelled`), and issue
  `POST /api/v1/runs/{run_id}/cancel` per run with `--reason` body passthrough; render per-run
  outcomes (accepted / completed / already terminal / failed) with the
  exit code reflecting the worst per-run outcome, and report nothing-to-cancel + exit 0 for a
  station with no non-terminal runs; update the usage and help text to
  `veriproc cancel [--yes] [--reason TEXT] (--station STATION_ID | TASK_ID/rN)`; verify with new
  CLI test cases (httptest server, `runCLI` pattern): mixed-state station cancels only non-terminal
  runs, reason reaches every request body, pagination is followed, a per-run failure does not abort
  the sweep and maps the exit code, empty sweep exits 0
- [x] 4.2 Replace the unconditional `--yes` gate in `cmdCancel` with the interactive confirmation
  policy for both forms: when stdin is a terminal (character-device check on `os.Stdin.Stat()`),
  prompt y/N via the existing `confirm()` helper identifying the run reference (with state from the
  resolution lookup when available) or the sweep's station and non-terminal run count (list runs
  before prompting); decline/EOF prints `aborted` to stderr, issues no cancellation, exits 0; when
  stdin is not a terminal and `--yes` is absent, keep the usage error; verify with CLI test cases:
  terminal-less invocation without `--yes` still refuses, `--yes` never prompts, interactive stdin
  + `y` proceeds and issues the request, interactive stdin + `n` or EOF aborts with no request and
  exit 0, single-run and sweep prompts both carry the identifying information
- [x] 4.3 Document the sweep and the confirmation policy in `docs/docs/08-cli.md` (syntax, y/N
  prompt and `--yes` bypass, non-interactive behavior, per-run outcome table, exit-code mapping,
  nothing-to-cancel behavior); verify the documented examples match the implemented `--help`
  output
## 5. Frontend: API client and delete dialog

- [x] 5.1 Extend `webapp/src/api/client.ts` (and `api/types.ts` as needed) with `deleteTask`,
  `deleteRun`, and `cancelAllRuns` methods bound to the new routes, `dry_run` support on deletes,
  and a `CleanReport` type mirroring the upstream report; verify with new cases in
  `webapp/tests/client.test.ts`
- [x] 5.2 Create `webapp/src/components/DeleteDialog.tsx`: fetches the dry-run preview on open,
  renders counts, task/run IDs, working roots, and filesystem errors in a scrollable
  plain-text report (full listing, mirroring the CLI delete output; per-target failures
  are listed when a confirmed deletion partially fails),
  confirm disabled until the preview loads and a busy state shown while a confirmed deletion is in
  flight (it may wait for cancellation of non-terminal targets), OK/dismiss actions, error
  surfacing for failed previews and failed confirmations; add styles in `styles.css`; verify with a
  new `DeleteDialog.test.tsx` covering preview render, dismiss-deletes-nothing, confirm calls the
  real delete, and preview failure display

## 6. Frontend: dashboard station row and task-box menu

- [x] 6.1 In `webapp/src/components/StationRow.tsx`, add "Cancel all running" to the station label
  context menu for operators (shown when the row reports non-terminal work), calling `cancelAllRuns`
  and refreshing; keep it independent of pause/unpause; verify with new `StationRow.test.tsx` cases:
  menu item calls `cancelAllRuns` once and refreshes, hidden for viewers, absent without non-terminal
  work
- [x] 6.2 In `StationRow.tsx`, add "Delete task…" to the task-box context menu for operators on
  every non-empty box regardless of run state, opening `DeleteDialog` with
  a task-delete preview and refreshing on success; verify with new `StationRow.test.tsx` cases:
  dialog opens with dry-run payload, offered for running/queued and terminal slots alike, dismiss
  leaves state unchanged

## 7. Frontend: station activity page

- [x] 7.1 In `webapp/src/pages/StationPage.tsx`, add a per-row actions column with Cancel (enabled
  for non-terminal, grayed for terminal) and a trash-bin Delete (enabled for every run regardless
  of state, opening `DeleteDialog` for that run); verify with new/extended `StationPage`
  tests (e.g. `StationPageActions.test.tsx`): cancel enable/disable per state and calls the cancel
  client method, trash opens the dialog and deletes on confirm for terminal and non-terminal rows
- [x] 7.2 Add select mode to `StationPage.tsx`: a Select toggle next to Config revealing a checkbox
  column, select all / unselect all scoped to the current page, and a separate button group (only
  while active) with "cancel selected" (loops per-run cancel over selected non-terminal runs) and
  "delete selected" (aggregate `DeleteDialog` merging per-run dry-run reports and sequential
  deletes, surfacing partial failures); verify with select-mode tests: toggle reveals controls,
  selection persists across sorts within the page, cancel/delete selected hit only selected rows,
  aggregated preview sums multiple reports
- [x] 7.3 Run `cd webapp && npx tsc --noEmit && npm test` and confirm the webapp suite passes

## 8. Frontend: task page

- [x] 8.1 In `webapp/src/pages/TaskPage.tsx`, add "delete task" and "delete current run" buttons
  next to cancel, enabled for operators regardless of run state (non-terminal targets are cancelled
  first by the relay), both opening `DeleteDialog`; on task-delete
  success navigate to the station page when `station_id` is known, else the dashboard; on run-delete
  success refresh runs and clear the selected run; verify with a new `TaskPage` test: dialog wiring
  for both buttons, state-independent availability, post-delete navigation

## 9. Docs and integration verification

- [x] 9.1 Update `docs/docs/10-web-console.md` for the new dashboard box semantics (one box per
  task, latest run status), the cancel-all menu action, delete flows with confirmation preview,
  station page row actions and select mode, and task page delete buttons; verify the
  `docs/docs_test.go` link/reference checks still pass
- [x] 9.2 Full verification sweep: `go vet ./...`, `go test ./...`, `cd webapp && npm run build`,
  plus a manual smoke of the built console against a stub instance (task-centric boxes with retried
  task, cancel-all on mixed-state station, delete preview→confirm on a terminal run, select-mode
  batch flows) summarised in the change notes

Change-notes summary (2026-11-29): implemented and verified — full Go suite, webapp suite (65 tests), npm build, and deployed to the e2e-vp stack (console 0.7.0-e2e) where the task-centric boxes with a retried task, cancel-all on a mixed-state station, delete preview→confirm on terminal runs, and select-mode batch flows were manually smoke-tested.
