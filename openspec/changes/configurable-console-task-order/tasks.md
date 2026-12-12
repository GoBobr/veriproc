# Tasks

## 1. Task creation time in station summaries

- [x] 1.1 Extend the station-summary slot representation with a UTC `task_created_at` timestamp sourced from the owning `tasks` record. Populate it for run-backed occupants through a summary-specific or run-list store projection (not one task query per run), and for accepted task-only occupants from `TaskRecord.CreatedAt`. Verify with `internal/stations/service_summary_test.go` and `internal/httpapi/stations_test.go`: a run-backed slot exposes the task timestamp, repeated retries of one task expose the same value even when run creation/terminal times differ, and a task-only slot exposes its task timestamp while continuing to omit `run_id`, `retry_index`, and `terminal_at`. (api: Station Status And Summary Endpoints — "Run-backed occupant carries task creation time", "Task-only occupant carries task creation time")

## 2. Console task-order configuration

- [x] 2.1 Add `ui.task_order` to the console `UIConfig` with constants/values `task_id`, `created_at`, and `status_grouped`; default an omitted value to `status_grouped` and reject unsupported values with an error listing all three. Verify with `internal/console/config_test.go` cases for the default, each valid mode, and an invalid value. (console: Gateway Configuration — "Console-wide task order", "Omitted task order defaults to status grouping", "Invalid task order rejected")

## 3. Dashboard ordering

- [x] 3.1 Extend `console.SummarySlot` to decode and preserve `task_created_at` without changing task-only versus run-backed identity detection. Pass the configured mode from `BuildInstanceDashboard` into `ExpandStationRow`; verify `internal/console` tests show the same console-wide mode applied to every managed instance and no per-instance setting is needed. (api: task_created_at decoding; console: Gateway Configuration — "Console-wide task order")
- [x] 3.2 Implement post-filter ordering in `ExpandStationRow`: preserve the current pools for `status_grouped`; sort one merged non-empty collection for `task_id` ascending or `created_at` newest-first; append empty slots; and truncate/count overflow afterward. Verify with focused `internal/console/dashboard_test.go` cases for all three modes, status changes not moving `task_id` occupants, equal-time task-ID tie-breaks, task-only occupants sorting by the same key, and newest-first task ordering remaining stable across retries with later run creation times. (console: Station Row Rendering — "Deterministic slot ordering", "Status-independent task ID ordering", "Newest-first task creation ordering")
- [x] 3.3 For `created_at` mode, sort timestamp-less occupants after timestamped occupants by task ID ascending, without substituting run creation, terminal, window, or upstream-order data. Verify with a mixed summary containing current timestamped occupants and legacy/missing-timestamp occupants, including two missing-timestamp tasks in reverse input order. (console: Station Row Rendering — "Missing task timestamps are deterministic")
- [x] 3.4 Keep hidden-acknowledgment, completed visibility/toggle handling, latest-run-per-task deduplication, and task-based overflow semantics common to all modes. Verify in `internal/console/dashboard_test.go` that hidden and aged-out tasks are absent in every mode, completed-in-interval visibility still applies, duplicate retries yield one box per task, each mode truncates to the configured slot count with the same overflow count, and task-only occupants survive truncation according to the selected mode. (console: Station Row Rendering — "Ordering preserves visibility and overflow semantics", "Overflow badge", "Interval counters")

## 4. Documentation

- [x] 4.1 Document `ui.task_order` in `docs/docs/10-web-console.md`, including all three modes, `status_grouped` as the default, `task_id` ascending, `created_at` newest-first with task-ID tie-break and missing-timestamp fallback, console-wide scope, and unchanged visibility/overflow rules. Verify with `go test ./docs` and a review against `internal/console/config.go` and `internal/console/dashboard.go`. (console: Gateway Configuration, Station Row Rendering)
- [x] 4.2 Document `task_created_at` in the station-summary section of `docs/docs/09-rest-api.md`, clarifying that it is the owning task's timestamp for both run-backed and task-only occupants and differs from run creation/terminal times. Verify with `go test ./docs` and a review against the station-summary JSON representation. (api: Station Status And Summary Endpoints)

## 5. Regression

- [ ] 5.1 Run focused and full verification: `go test ./internal/stations ./internal/httpapi ./internal/console -count=1`, `go test ./... -count=1`, `openspec validate configurable-console-task-order --strict`, and `git diff --check`; verify all exit zero and that all modified scenarios have a corresponding test. (all modified console and API requirements)

## Workflow follow-up

- After implementation and review, set `ui.task_order: task_id` in `/tcenas2/CO2M/user/leonid/e2e-vp/config/console.yaml`, recreate the e2e-vp console, and confirm that `map-l2` job `114239` remains in task-ID order regardless of its failed state.
- Archive the change after review, then validate the main specs and archived content.