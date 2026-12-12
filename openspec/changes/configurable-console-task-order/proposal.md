# Proposal

## Why

The dashboard currently has one task-ordering policy: current/actionable work is grouped by status before completed history. That is useful for dynamic operational pipelines, but static data-processing campaigns such as the e2e-vp group need a fixed, predictable job sequence that does not move a failed job into the middle of the display merely because its status changed. Operators need to choose the task-ordering policy appropriate to each console deployment.

This change is separate from `publication-retry-and-overwrite`; it concerns task presentation and the additive summary timestamp needed to support it, not publication behavior.

## What Changes

- Add a console-wide `ui.task_order` configuration setting supporting:
  - `task_id`: order all visible task occupants by task ID **ascending**, regardless of status.
  - `created_at`: order all visible task occupants by task creation time **newest first**, with ascending task ID as a deterministic tie-breaker. This uses the task's creation time, not the creation time of its latest run, so retries do not move a task.
  - `status_grouped` (default): preserve the current dynamic grouping of running, queued/accepted, failed/cancelled, completed, then empty slots, with task ID ascending within each group.
- Apply the selected ordering to one-task-per-slot dashboard occupants after the existing visibility, hidden-acknowledgment, and latest-run-per-task deduplication rules, and before visible-slot truncation and overflow calculation. Empty slots follow all non-empty occupants in every mode.
- Since station-summary slots currently carry no task creation time, add an additive `task_created_at` field for both run-backed and task-only occupants. The timestamp comes from the task record and allows the console to provide the same ordering semantics for retried and preparatory-stage tasks.
- Validate `ui.task_order`, defaulting an omitted setting to `status_grouped` so existing console configurations retain their current behavior. Unsupported values are rejected at startup.
- Document the console configuration and summary timestamp in the as-built docs. The e2e-vp console may subsequently select `task_id`; that deployment configuration change is separate from this proposal.

No CLI, executor, scheduler, persistence-schema, or webapp rendering-contract change is required. The REST API change is an additive station-summary field; the browser continues to render the gateway-provided order.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `console`: dashboard task ordering becomes configurable through `ui.task_order` with `task_id`, `created_at`, and `status_grouped` policies, while preserving task identity, visibility, overflow, and empty-slot semantics.
- `api`: station-summary slot occupants include the owning task's creation timestamp so task-level chronological ordering is available to clients.

## Impact

- **Affected layers:** operator console configuration/gateway and the upstream station-summary REST representation.
- **Code:** `internal/console/config.go`, `internal/console/dashboard.go`, `internal/console/upstream.go`, `internal/stations/service.go`, and their tests.
- **Configuration:** console `ui.task_order`; e2e-vp can select `task_id` without per-instance duplication.
- **Documentation:** `docs/docs/10-web-console.md` and the station-summary material in `docs/docs/09-rest-api.md`.
- **Compatibility:** omitted configuration retains the current `status_grouped` behavior. Adding `task_created_at` is wire-compatible because older clients ignore unknown fields and existing fields are unchanged.
- **Out of scope:** per-instance or per-station ordering policy, a browser-side reordering control, changes to which completed/failed tasks are visible, and changes to station summary ownership or execution state.