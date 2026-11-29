# Spec Delta

## ADDED Requirements

### Requirement: Task-Centric Slot Occupancy

Dashboard station-row boxes SHALL represent tasks, not individual runs: at most one non-empty box
per task SHALL be rendered, reflecting the status of the task's latest run.

#### Scenario: Multiple runs of one task show one box

- **GIVEN** a task with two visible runs (for example a failed first attempt and a running retry)
- **WHEN** the station row is rendered
- **THEN** exactly one box is shown for the task
- **AND** the box kind and color reflect the latest run (highest `retry_index`; ties broken by
  latest creation time)
- **AND** the box carries the latest run's `task_id` and `retry_index` identity

#### Scenario: Fetch cap exceeds visible slots

- **GIVEN** the gateway requests upstream station summaries
- **WHEN** run-based occupants could crowd out other tasks within the visible slot count
- **THEN** the gateway MUST request an occupant cap strictly larger than the visible slot count
  before deduplicating to one occupant per task and truncating to the visible slot count
- **AND** the visible slot count and overflow badge MUST be task-based after deduplication

#### Scenario: Box actions act on the representing run

- **GIVEN** a deduplicated task box
- **WHEN** an operator triggers cancel, hide, push, or navigation on the box
- **THEN** the action targets the run identified by the box's `task_id` and `retry_index` (the
  latest run)
- **AND** retry targets the task as before

#### Scenario: Hidden acknowledgment survives deduplication

- **GIVEN** the latest run of a task is failed or cancelled and hidden by the operator
- **WHEN** the station row is rendered
- **THEN** no box is shown for that task, even when older runs of the task exist (older runs are never
  shown once superseded by a newer run)
- **AND** a later new run of the same task makes the box visible again with the new run's status

### Requirement: Delete Confirmation Dialog

Every console delete action SHALL open a confirmation dialog before any destructive call is made.
The dialog SHALL show the upstream dry-run deletion report — the same information the CLI prints:
per-table deletion counts, task and run IDs, and working-root paths to be removed — plus
confirmation and dismiss actions. Console deletions SHALL always be non-cascade.

#### Scenario: Dry-run preview before deletion

- **GIVEN** an operator triggers a delete action (task box menu, station page row or selection, or
  task page button)
- **WHEN** the confirmation dialog opens
- **THEN** it queries the upstream deletion endpoint in dry-run mode and displays the resulting
  report before any deletion happens
- **AND** nothing is deleted when the operator dismisses the dialog

#### Scenario: Confirmation deletes with non-cascade semantics

- **GIVEN** the confirmation dialog is open with a preview shown
- **WHEN** the operator confirms
- **THEN** the gateway issues the deletion without the cascade flag, preserving descendant tasks
  and upstream references as the upstream non-cascade deletion semantics define
- **AND** the console MUST NOT offer a cascade option

#### Scenario: Non-terminal targets are cancelled before deletion

- **GIVEN** a run that is not in a terminal state (complete, failed, cancelled), or a task with any
  non-terminal run
- **WHEN** the operator confirms deletion of that target
- **THEN** the gateway MUST request cancellation of that run (or of every non-terminal run of the
  task) before issuing the deletion
- **AND** the deletion is issued only once the cancelled run(s) reach a terminal state within a
  bounded wait window
- **AND** if a run fails to cancel, cancellation is refused, or the wait window expires, nothing is
  deleted for that target and the reason is surfaced to the operator

#### Scenario: Partial failure surfaces in dialog

- **GIVEN** the confirmed deletion or its dry-run preview fails for some targets
- **WHEN** the outcome returns
- **THEN** the dialog or page MUST surface the failure reason per target rather than silently
  dropping it

#### Scenario: Batch selection aggregates previews

- **GIVEN** the operator selects multiple runs and triggers delete selected
- **WHEN** the confirmation dialog opens
- **THEN** it shows an aggregated preview summing the per-target dry-run reports (deletion counts,
  run IDs, working roots) with the number of selected targets

#### Scenario: Task deletion navigates away

- **GIVEN** the task detail page is open and the operator confirms task deletion
- **WHEN** the deletion succeeds
- **THEN** the page navigates away from the deleted task (to the station view when the task
  station is known, otherwise to the dashboard)

### Requirement: Station Cancel All Running

The console gateway SHALL expose a station-scoped cancel action that requests cancellation of
every non-terminal run of that station. The action SHALL NOT pause the station and SHALL NOT
otherwise change station state.

#### Scenario: Operator cancels all from station menu

- **GIVEN** an operator right-clicks a station label
- **WHEN** the station has running and queued runs
- **THEN** the context menu offers cancel-all and invoking it requests cancellation of every
  non-terminal run of the station through the upstream per-run cancellation endpoint
- **AND** the station paused state is unchanged

#### Scenario: Terminal runs are skipped

- **GIVEN** a station with terminal and non-terminal runs
- **WHEN** cancel-all is invoked
- **THEN** only non-terminal runs receive cancellation requests
- **AND** terminal runs and already-terminal transitions observed during the sweep are reported as
  skipped, not failed

#### Scenario: Partial failure is reported per run

- **GIVEN** some cancellation requests fail upstream
- **WHEN** the cancel-all operation completes
- **THEN** the response reports per-run outcomes (cancelled, skipped, failed with reason) so the
  operator can retry individual cancellations

#### Scenario: Cancel-all is audited

- **GIVEN** an operator invokes cancel-all
- **WHEN** the operation finishes
- **THEN** the gateway audit log records the action with the station, instance, counts, and
  outcome

#### Scenario: Viewer cannot cancel-all

- **GIVEN** a viewer-role session
- **WHEN** the station context menu is opened
- **THEN** cancel-all is not offered, and a direct API call is rejected like other mutating
  console endpoints

## MODIFIED Requirements

### Requirement: Station Row Rendering

Each station row SHALL render a fixed station label on the left, a strip of a configurable number of
visible execution slots (default 12) with at most one non-empty box per task, and per-interval
success and failure counters on the right.

#### Scenario: Slot semantics and colors

- **GIVEN** a station row is rendered
- **WHEN** each slot is displayed
- **THEN** an empty slot is rendered in neutral gray
- **AND** a task whose latest run is running is rendered in an active accent color such as blue
- **AND** a task whose latest run is queued, accepted, or dispatching is rendered in a neutral pending color such as slate or gray
- **AND** failed tasks (latest run failed or cancelled, or failed with no run ever created) MUST remain visible in red until an operator
  explicitly hides them
- **AND** completed tasks MUST remain visible for a configurable visibility timeout (30s recommended) and MUST
  disappear automatically after the backend observes successful terminal completion and the timeout expires,
  except while the completed-runs toggle is active, in which case they MUST remain visible until their
  terminal timestamp falls outside the selected interval

#### Scenario: Deterministic slot ordering

- **GIVEN** visible slot occupants (one per task)
- **WHEN** they are ordered
- **THEN** the ordering MUST be deterministic: tasks with running runs oldest first by run start time, tasks with
  completed runs within the visibility timeout newest first by terminal timestamp, queued or accepted tasks oldest first by
  task creation time, failed or cancelled tasks still visible newest first by
  terminal timestamp, then empty slots
- **AND** if an occupant lacks terminal or creation timestamps the gateway MAY use another stable deterministic
  fallback such as upstream list order or retry index

#### Scenario: Overflow badge

- **GIVEN** more non-empty task occupants exist than visible slots
- **WHEN** the row is rendered
- **THEN** the row MUST display an overflow badge such as `+5` counting tasks beyond the visible slot count, rather
  than silently truncating the count

#### Scenario: Interval counters

- **GIVEN** the right side of a station row
- **WHEN** counters are displayed
- **THEN** `cnt_succ` MUST count runs or tasks reaching successful completion during the selected interval and
  `cnt_fail` MUST count runs or tasks reaching failed or cancelled terminal state during the interval
- **AND** the implementation MUST document whether counters are task-based or run-based, with run-based
  counting preferred

### Requirement: Station Context Menu

Right-clicking a station name SHALL open a context menu; for viewers it MUST NOT expose mutating actions.

#### Scenario: Operator station actions

- **GIVEN** an operator user right-clicks a station name
- **WHEN** the menu opens
- **THEN** it MUST offer pause station, unpause station, submit task, and cancel-all for the
  station's non-terminal runs
- **AND** only one of pause or unpause MAY be enabled at a time according to current station state
- **AND** cancel-all MUST issue run cancellations without changing the station paused state

#### Scenario: Submit dialog validation

- **GIVEN** an operator opens the submit flow
- **WHEN** the dialog is displayed
- **THEN** it MUST contain a read-only station identifier, start time, end time, optional force checkbox,
  optional client metadata or comment field, and submit and cancel actions
- **AND** it SHOULD support RFC 3339 entry and a browser-native date-time control
- **WHEN** start and end times are invalid or inverted
- **THEN** the submission MUST be rejected by request validation

### Requirement: Task-Box Context Menu

Right-clicking a task box SHALL open a context menu scoped to the task the box represents, with actions acting on the task's latest run where run-scoped.

#### Scenario: Box actions per state

- **GIVEN** an operator user right-clicks a task box
- **WHEN** the task's latest run is running or queued
- **THEN** the menu MUST offer kill or cancel, targeting the latest run
- **WHEN** the task's latest run is failed or cancelled and terminal
- **THEN** the menu MUST offer retry, which creates a new run for the underlying task, and if still visible
  it MUST offer hide-from-view acknowledgment
- **WHEN** the task's latest run is a completed canonical run
- **THEN** retry SHOULD NOT be offered by default
- **AND** the UI label MAY be `Kill` but the backend API operation MUST remain `cancel`
- **AND** hide-from-view MUST affect dashboard visibility only and MUST NOT delete records, files, logs, or artifacts

#### Scenario: Box delete action

- **GIVEN** an operator user right-clicks a non-empty task box
- **WHEN** the menu opens
- **THEN** it MUST offer delete task, which opens the delete confirmation dialog with the upstream
  dry-run report before any deletion is issued
- **AND** when the task has non-terminal runs, the confirmed deletion cancels them first and waits
  for terminal state before deleting

#### Scenario: Box click navigation

- **GIVEN** a non-empty task box
- **WHEN** the user primary-clicks it
- **THEN** the task detail page MUST open in a new browser tab

### Requirement: Task Detail Page Layout

The task detail page SHALL contain three main panes: general task and run information, a working-root
browser, and a quick-view pane.

#### Scenario: Header information

- **GIVEN** the task detail page
- **WHEN** the header is rendered
- **THEN** it MUST display `task_id`, current selected run reference, station identifier, task window start
  and end, run state, upstream instance identifier, working-root path when access policy allows, and
  links or buttons for cancel, retry, delete task, delete current run, and refresh when authorized

#### Scenario: Task and run delete buttons

- **GIVEN** the task detail page and an operator session
- **WHEN** the header action buttons are rendered
- **THEN** delete current run and delete task are offered regardless of run state
- **AND** both open the delete confirmation dialog with the upstream dry-run report
- **AND** a confirmed deletion of a non-terminal current run cancels it first, and a confirmed task
  deletion cancels every non-terminal run of the task first
- **AND** task deletion navigates away from the page on success

#### Scenario: Run selector

- **GIVEN** a task with more than one run
- **WHEN** the run selector is used to switch runs
- **THEN** the working-root browser and quick-view data MUST refresh for the selected run without leaving the page

### Requirement: Station Activity Table

Clicking a station label SHALL open a station activity page in a new browser tab displaying a paginated,
sortable table of all runs for that station, with per-row cancel and delete actions and a select mode for
batch operations.

#### Scenario: Table columns

- **GIVEN** the station activity page
- **WHEN** runs are listed
- **THEN** the table MUST contain at minimum `task_id` linked to the task detail page, `retry_index` rendered
  as a coloured badge, `created_at`, `working_root`, a coloured `state` button that opens the task detail
  page in a new tab when clicked, and a per-row actions column
- **AND** adjacent runs belonging to the same task SHOULD be visually grouped

#### Scenario: Per-row cancel and delete

- **GIVEN** an operator session on the station activity page
- **WHEN** the per-row actions are rendered
- **THEN** cancel is offered for non-terminal runs and grayed out for terminal runs
- **AND** delete (trash bin) is offered for every run regardless of state
- **AND** delete opens the delete confirmation dialog for that run before any deletion is issued, and
  a confirmed deletion of a non-terminal run cancels it first

#### Scenario: Select mode

- **GIVEN** the station activity page
- **WHEN** select mode is toggled (button next to Config)
- **THEN** a checkbox column appears, and a separate button group with select all, unselect all, cancel
  selected, and delete selected is shown only while select mode is active
- **AND** select all and unselect all apply to the runs visible on the current page
- **WHEN** cancel selected is invoked
- **THEN** cancellation is requested for each selected non-terminal run
- **WHEN** delete selected is invoked
- **THEN** an aggregated delete confirmation dialog is shown before any deletion is issued

#### Scenario: Sorting and pagination

- **GIVEN** the runs table
- **WHEN** the operator interacts with it
- **THEN** it MUST support server-side sorting by `run_id` (default), `created_at`, and `task_id` with
  ascending and descending direction, and clicking a column header MUST toggle the sort direction
- **AND** it MUST support cursor-based pagination with a configurable page size, default 50 configurable via
  the `ui.station_runs_page_size` key, and a page-size selector offering 10, 25, 50, and 100 runs per page
- **AND** status colours MUST be consistent with the dashboard slot colour scheme

#### Scenario: Station runs endpoint

- **GIVEN** the console gateway
- **WHEN** the frontend requests station runs
- **THEN** the gateway MUST expose a station runs endpoint that proxies run-list queries to the upstream
  `GET /api/v1/runs` endpoint scoped to the station identified by the path parameter
- **AND** it MUST pass through pagination, sorting, and state filter query parameters and return the upstream
  response including the `next_cursor` pagination token

### Requirement: Station Summary Contract

For each station, the upstream or adapter layer SHALL expose station identifier, paused state, count of
currently running runs, count of currently queued or accepted tasks, an ordered list of visible slot
occupants before console-local hidden-run suppression, success and failure counters for a
caller-supplied interval, and a last-authoritative-refresh timestamp.

#### Scenario: Gateway merges hidden runs

- **GIVEN** an upstream station summary
- **WHEN** the gateway builds the dashboard response
- **THEN** it MUST merge the summary with its own hidden-run acknowledgment table before returning it
- **AND** completed runs MUST remain visible only until the configured completed-run visibility timeout
  expires, or, while the completed-runs toggle is active, until their terminal timestamp precedes the
  request since window
- **AND** failed or cancelled runs MUST remain visible until hidden through the console acknowledgment action
- **AND** console-local hiding MUST never call an upstream deletion operation and never mutate upstream run,
  task, artifact, log, or working-root state

#### Scenario: Presentation responsibilities

- **GIVEN** the upstream station summary
- **WHEN** it is returned
- **THEN** it contains only non-empty visible occupants
- **AND** empty slots, overflow badges, task-centric deduplication of occupants, and hidden-run suppression are presentation responsibilities of the
  console gateway and frontend
- **AND** if the gateway needs an overflow count beyond what the summary includes, it MUST compute it from
  summary counts plus additional task/run queries or document that overflow is unavailable

#### Scenario: Oversized fetch for deduplication

- **GIVEN** the gateway renders a task-centric station row with a visible slot count
- **WHEN** it requests the upstream station summary
- **THEN** it MUST request an occupant slot cap larger than the visible slot count so multiple runs of one
  task cannot crowd out other tasks before console-side deduplication
- **AND** the upstream summary itself remains run-derivable; task-centric occupancy is not an upstream
  requirement

#### Scenario: Enriching failed tasks with no run

- **GIVEN** the upstream summary is run-derived and omits failed tasks that never created a run
- **WHEN** the gateway prepares the dashboard
- **THEN** it MAY supplement the failed-slot population from `GET /api/v1/tasks` or an equivalent
  authoritative task-list endpoint, keyed by `(task_id, retry_index)` or another stable console identity

#### Scenario: Visibility timeout alignment

- **GIVEN** an upstream station summary
- **WHEN** completed runs age past any timeout configured on the gateway
- **THEN** the upstream MUST NOT exclude them from the summary slot list by age; all completed-slot pruning
  by visibility timeout or since window is a presentation responsibility owned solely by the console gateway

#### Scenario: Pause semantics

- **GIVEN** a paused station
- **WHEN** new tasks are accepted
- **THEN** pausing prevents dispatch of prepared `ready` runs for that station while accepted tasks may still
  be admitted and prepared into queued ready runs, so operators can see queued work accumulate

#### Scenario: Upstream authorization

- **GIVEN** upstream authentication is enabled
- **WHEN** station endpoints are called
- **THEN** mutating endpoints require upstream `operator` authorization and read endpoints require a valid
  reader or operator token

**Additional normative rules for this requirement:**

- `GET /api/v1/stations` MUST return an `items` array with at minimum `station_id`, `station_name` when
  known, and `paused`
- `GET /api/v1/stations/summary?since=...` MUST return `since` and `items`, using a default interval of
  approximately 24 hours when `since` is omitted, with each item containing `station_id`, `station_name`
  when known, `paused`, `running_count`, `queued_count`, `counts.success`, `counts.failure`, `slots`, and
  `last_refresh`
- `GET /api/v1/stations/{station_id}/summary?since=...` MUST return the same summary object under the
  `station` field together with `since`
- summary slot occupants MUST contain `kind` (one of `running`, `completed`, `queued`, `failed`),
  `run_id` when applicable, `task_id`, `retry_index`, `state`, and `terminal_at` for terminal runs when known

### Requirement: Gateway Minimum API Surface

The console gateway SHALL expose UI-oriented dashboard endpoints rather than forcing the browser to assemble
many upstream calls. The minimum endpoints are:

#### Scenario: Pre-shaped dashboard response

- **GIVEN** the dashboard endpoint
- **WHEN** it responds
- **THEN** the response MUST already contain station rows expanded into a UI-friendly shape with instance
  status, `since`, `last_refresh`, per-station paused state, success/failure counts, task-deduplicated slot
  occupants with kinds and task/retry identity, and an overflow count counting tasks beyond the visible
  slot count

**Additional normative rules for this requirement:**

- `GET /api/console/instances`
- `GET /api/console/instances/{instance_id}/dashboard?since=...&completed=...` (the `completed` flag is
  optional and additive; omitting it keeps the visibility-timeout behavior)
- `POST /api/console/instances/{instance_id}/stations/{station_id}/pause`
- `POST /api/console/instances/{instance_id}/stations/{station_id}/unpause`
- `POST /api/console/instances/{instance_id}/stations/{station_id}/cancel-all` (cancels every non-terminal
  run of the station; reports per-run outcomes; does not pause the station)
- `POST /api/console/instances/{instance_id}/stations/{station_id}/submissions`
- `GET /api/console/instances/{instance_id}/stations/{station_id}/config`
- `POST /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/cancel`
- `POST /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/hide?station_id=...`
- `POST /api/console/instances/{instance_id}/tasks/{task_id}/retry`
- `DELETE /api/console/instances/{instance_id}/tasks/{task_id}` (proxies upstream task deletion; supports
  `dry_run=true`; always non-cascade)
- `DELETE /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}` (proxies upstream run
  deletion; supports `dry_run=true`; always non-cascade)
- `GET /api/console/instances/{instance_id}/tasks/{task_id}`
- `GET /api/console/instances/{instance_id}/tasks/{task_id}/runs`
- `GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/tree`
- `GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/file?path=...`
- `GET /api/console/instances/{instance_id}/stations/{station_id}/runs?limit=...&cursor=...&sort=...&order=...`

### Requirement: Upstream Capability Slice

The upstream capabilities required by the console SHALL exist somewhere authoritative — directly in
`veriprocd` or in a tightly coupled adapter layer — and MUST be treated as a concrete implementation
slice verified with automated unit tests before or alongside the console gateway rollout.

#### Scenario: Reference upstream API

- **GIVEN** a console gateway targeting this repository
- **WHEN** consuming upstream capabilities
- **THEN** it SHOULD use the reference `/api/v1` endpoints: `GET /api/v1/stations`,
  `GET /api/v1/stations/summary?since=...`, `GET /api/v1/stations/{station_id}/summary?since=...`,
  `POST /api/v1/stations/{station_id}/pause`, `POST /api/v1/stations/{station_id}/unpause`, and
  `GET /api/v1/tasks/{task_id}/runs`
- **AND** it SHOULD reuse existing upstream endpoints for tasks, runs, retry, cancel, jobs, artifacts, logs,
  task deletion, and run deletion

**Additional normative rules for this requirement:**

Minimum upstream capabilities:

- list stations with current paused or active state
- summarize queued and running work per station
- summarize failed or cancelled runs per station with stable task and retry identity
- list failed tasks by station and terminal state to surface immediately-failed tasks with no run
- pause a station
- unpause a station
- retry an eligible task
- retrieve run lists for a task
- cancel an individual run by stable identity
- delete a task and delete a run with dry-run reporting of what would be removed
