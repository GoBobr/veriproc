# Spec Delta

## ADDED Requirements

### Requirement: Unprepared Task Dashboard Occupancy

Dashboard station rows SHALL expose accepted tasks that have never had a run as queued task-only occupants instead of leaving them visible only in the scalar queue count. Task-only occupants MUST NOT be presented as synthetic runs.

#### Scenario: Paused held task occupies a visible queued box
- **GIVEN** a paused station with an accepted task that has no run
- **WHEN** the operator views the dashboard station row
- **THEN** one non-empty queued box represents that task
- **AND** the box uses neutral pending styling and carries the task identity
- **AND** it does not expose a run reference, retry index, or run-scoped cancel action

#### Scenario: Current occupancy is not crowded out by completed history
- **GIVEN** more completed occupants than the upstream summary slot cap
- **AND** an accepted task-only queued occupant for the station
- **WHEN** the summary and station row are built
- **THEN** the queued task remains represented before older completed history is truncated

#### Scenario: Real run supersedes task-only occupancy
- **GIVEN** a task observed both as an accepted task-only occupant and as a run-backed occupant during a refresh
- **WHEN** the console deduplicates the station row
- **THEN** exactly one box is shown for the task
- **AND** the box reflects the real run

#### Scenario: Task-only box opens task without retry identity
- **GIVEN** a queued task-only box
- **WHEN** the operator activates it
- **THEN** the task detail page opens without a retry segment
- **AND** no `r0` or other fabricated run reference is displayed

### Requirement: Unprepared Tasks In Station Activity

The station activity view SHALL include tasks that have never had a run, including accepted tasks held at admission and tasks that failed before run creation. Run-backed pagination MUST remain unchanged, and task-only activity MUST NOT be represented as synthetic run rows.

#### Scenario: Held accepted task appears while paused
- **GIVEN** a paused station with an accepted task that has no run
- **WHEN** the operator opens the station activity view
- **THEN** the task appears in a queued task-only section with state `accepted`
- **AND** its task link opens the task without a retry segment
- **AND** the view indicates that admission has not created a run

#### Scenario: Preparation failure appears with its reason
- **GIVEN** a task that failed during input resolution before a run was created
- **WHEN** the operator opens the station activity view for its destination station
- **THEN** the task appears in a failed task-only section
- **AND** the failure summary from the task record is visible
- **AND** the task does not appear in the run table

#### Scenario: Empty runs with task activity do not produce empty state
- **GIVEN** a station with no runs on the current run page
- **AND** one or more task-only accepted or failed records
- **WHEN** the station activity view is rendered
- **THEN** the task-only records remain visible
- **AND** the view does not claim that there is no station activity

#### Scenario: Run pagination remains independent
- **GIVEN** task-only activity and multiple pages of run-backed activity
- **WHEN** the operator changes run page, sort order, or page size
- **THEN** task-only activity remains available from the station activity response
- **AND** run cursor pagination continues to operate on runs only

### Requirement: Task-Only Activity Actions

Task-only boxes and station activity rows SHALL expose actions that are valid without a run and MUST suppress run-scoped operations until a real run exists.

#### Scenario: Accepted task-only actions
- **GIVEN** an accepted task-only box or station activity row
- **WHEN** an operator opens its actions
- **THEN** opening the task and deleting the task are available
- **AND** retry, cancel, run logs, run files, and working-root actions are not offered

#### Scenario: Failed task-only actions
- **GIVEN** a failed task-only box or station activity row
- **WHEN** an operator opens its actions
- **THEN** opening the task, retrying the task, and deleting the task are available
- **AND** cancel and all run-scoped navigation remain unavailable

#### Scenario: Failed task-only hide uses task identity
- **GIVEN** a failed task-only box on the dashboard
- **WHEN** an operator hides it from view
- **THEN** the console records a task-only acknowledgment without a run retry index
- **AND** no run-scoped endpoint is called and upstream task history is unchanged

#### Scenario: Task-only records are excluded from run batch selection
- **GIVEN** the station activity page is in select mode
- **WHEN** the operator selects all or deletes/cancels selected runs
- **THEN** only run-backed rows are selected or targeted
- **AND** no request is sent to an endpoint using a fabricated run identity

## MODIFIED Requirements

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
- **THEN** it contains only non-empty visible occupants, including accepted task-only queued occupants
- **AND** empty slots, overflow badges, task-centric deduplication of occupants, and hidden-run suppression are presentation responsibilities of the
  console gateway and frontend
- **AND** if the gateway needs an overflow count beyond what the summary includes, it MUST compute it from
  summary counts plus additional task/run queries or document that overflow is unavailable

#### Scenario: Oversized fetch for deduplication

- **GIVEN** the gateway renders a task-centric station row with a visible slot count
- **WHEN** it requests the upstream station summary
- **THEN** it MUST request an occupant slot cap larger than the visible slot count so multiple runs of one
  task cannot crowd out other tasks before console-side deduplication
- **AND** current accepted task-only and queued run occupants MUST be emitted ahead of completed history
  when the upstream cap is applied

#### Scenario: Enriching failed tasks with no run

- **GIVEN** the upstream summary omits failed tasks that never created a run
- **WHEN** the gateway prepares the dashboard
- **THEN** it MAY supplement the failed-slot population from `GET /api/v1/tasks` or an equivalent
  authoritative task-list endpoint, keyed by `(task_id, retry_index)` or another stable console identity
- **AND** accepted task-only occupancy comes from the upstream summary rather than a separate console-only
  queue approximation

#### Scenario: Visibility timeout alignment

- **GIVEN** an upstream station summary
- **WHEN** completed runs age past any timeout configured on the gateway
- **THEN** the upstream MUST NOT exclude them from the summary slot list by age; all completed-slot pruning
  by visibility timeout or since window is a presentation responsibility owned solely by the console gateway

#### Scenario: Pause semantics

- **GIVEN** a paused station and accepted tasks destined for it
- **WHEN** dispatcher admission runs
- **THEN** those tasks remain accepted with no run and retain visible queued occupancy
- **AND** unpausing makes them eligible for normal admission and preparation
- **AND** pause does not cancel or suspend active runs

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
- summary slot occupants MUST contain `kind` (one of `running`, `completed`, `queued`, `failed`), `task_id`,
  `state`, and `terminal_at` for terminal runs when known
- run-backed occupants MUST contain `retry_index`, including an explicit zero for r0, and SHOULD
  contain `run_id`; accepted task-only queued occupants MUST omit `run_id`, `retry_index`, and
  `terminal_at`

### Requirement: Station Activity Table

Clicking a station label SHALL open a station activity page in a new browser tab displaying task-only
activity plus a paginated, sortable table of runs for that station, with per-row actions and a select mode
for batch run operations.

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
- **AND** the response MUST include a separate task-only collection for tasks whose
  `latest_retry_index` is null or absent, preserving task ID, state, creation time, and failure summary when known
- **AND** task-only collection failure MUST be best-effort and MUST NOT fail the run list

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
- **THEN** the ordering MUST be deterministic and current/actionable work MUST precede ephemeral completed
  history: tasks with running runs, queued or accepted tasks including task-only accepted tasks, failed or
  cancelled tasks still visible, completed tasks within the visibility timeout, then empty slots
- **AND** if an occupant lacks terminal or creation timestamps the gateway MAY use another stable deterministic
  fallback such as upstream list order, task ID, or retry index
- **AND** this ordering MUST be applied before visible-slot truncation so accepted task-only occupancy and
  actionable failures are not hidden behind completed history

#### Scenario: Overflow badge

- **GIVEN** more non-empty task occupants exist than visible slots
- **WHEN** the row is rendered
- **THEN** the row MUST display an overflow badge such as `+5` counting tasks beyond the visible slot count,
  rather than silently truncating the count

#### Scenario: Interval counters

- **GIVEN** the right side of a station row
- **WHEN** counters are displayed
- **THEN** `cnt_succ` MUST count runs or tasks reaching successful completion during the selected interval and
  `cnt_fail` MUST count runs or tasks reaching failed or cancelled terminal state during the interval
- **AND** the implementation MUST document whether counters are task-based or run-based, with run-based
  counting preferred