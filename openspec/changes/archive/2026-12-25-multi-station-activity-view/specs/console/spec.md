# Spec Delta

## MODIFIED Requirements

### Requirement: Multi-Instance Dashboard Grid

The main page SHALL present a grid of instance blocks that collapses responsively on narrow screens
without losing core controls.
- a typical wide-screen layout SHOULD allow three blocks per row
- on narrower screens the grid MUST collapse to two columns and then one column

#### Scenario: Instance block contents

- **GIVEN** the dashboard is rendered
- **WHEN** an instance block is displayed
- **THEN** it MUST contain an instance title and health indicator, a last-refresh timestamp, a date-time
  picker selecting the beginning of the statistics interval, optional quick presets (e.g. last 6h/24h/3d/7d),
  a completed-runs toggle as specified by the Completed Interval Toggle requirement, and a scrollable list of
  station rows
- **AND** it MUST contain a Station view link in the instance card header next to the health indicator that
  opens the instance's station activity view with all stations selected
- **AND** the selected interval MUST mean from the selected timestamp until current backend time
- **AND** counters in that instance block MUST be computed against that interval

#### Scenario: Instance card opens all-station station view

- **GIVEN** an instance block on the dashboard
- **WHEN** the user activates the Station view link in the instance card header
- **THEN** the station activity page for that instance opens in the same browser tab with all stations selected
- **AND** the page title shows the instance identifier followed by `all stations`
- **AND** the link is available to viewer and anonymous read-only sessions

### Requirement: Station Activity Table

Clicking a station label SHALL open the station activity page in the same browser tab. The page displays task-only activity plus a paginated, sortable run table for one station, a subset of stations, or all stations, selected through the title-inline station filter, with per-row actions and a select mode for batch run operations. Task detail links retain their new-tab behavior.

#### Scenario: Same-window station navigation

- **GIVEN** a dashboard with station rows
- **WHEN** the operator clicks a station label
- **THEN** the station activity page opens in the same browser tab via the hash route
- **AND** browser back returns to the dashboard
- **AND** task detail links on the station activity page continue to open in a new tab

#### Scenario: Table columns

- **GIVEN** the station activity page
- **WHEN** runs are listed
- **THEN** the table MUST contain at minimum `task_id` linked to the task detail page, `retry_index` rendered
  as a coloured badge, `created_at`, `working_root`, a coloured `state` button that opens the task detail
  page in a new tab when clicked, and a per-row actions column
- **AND** adjacent runs belonging to the same task SHOULD be visually grouped
- **AND** it MUST NOT add a separate station-name column because task and run identifiers already encode
  the destination station prefix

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
- **THEN** it MUST support server-side sorting by `created_at`, `run_id`, and `task_id` with ascending
  and descending direction
- **AND** on first open the page MUST request `created_at` descending so the newest runs appear first
- **AND** clicking a column header MUST switch to that column or toggle the sort direction when it is
  already active
- **AND** it MUST support cursor-based pagination with a configurable page size, default 50 configurable via
  the `ui.station_runs_page_size` key, and a page-size selector offering 10, 25, 50, and 100 runs per page
- **AND** sorting and pagination MUST apply across the selected station set rather than only one station
- **AND** status colours MUST be consistent with the dashboard slot colour scheme

#### Scenario: Station filter summary and dropdown

- **GIVEN** the station activity page for an instance with configured stations
- **WHEN** the page header renders
- **THEN** the station selection MUST appear inline in the page title as a dropdown trigger with a chevron
- **AND** the collapsed trigger MUST show the single selected station id when one station is selected
- **AND** it MUST show selected station ids joined with ` + `, truncating to `+N more` when long
- **AND** it MUST show `all stations` when every configured station is selected
- **AND** it MUST show `no stations` when no station is selected
- **AND** opening the dropdown MUST list every configured station with a checkbox and a paused marker when
  that station is paused

#### Scenario: Explicit select all and unselect all

- **GIVEN** the station filter dropdown is open
- **WHEN** the operator activates Select all
- **THEN** every configured station is checked, the title shows `all stations`, and runs for all configured
  stations are listed
- **WHEN** the operator activates Unselect all
- **THEN** every station is unchecked, the title shows `no stations`, the view shows an empty-state prompt,
  and no station-runs request is issued
- **WHEN** the operator checks one station from the `no stations` state
- **THEN** the selection becomes a subset containing only that station
- **AND** checking every configured station canonicalizes the selection to `all stations`

#### Scenario: Station selection in the URL

- **GIVEN** a selected subset, all-stations, or no-stations state
- **WHEN** the page is reloaded or the hash is opened in another tab
- **THEN** the station selection MUST be restored from the URL hash
- **WHEN** a legacy station URL without station-selection parameters is opened
- **THEN** the station in the path MUST be the single selected station
- **WHEN** an instance-level station URL without a station path segment or selection parameters is opened
- **THEN** the station activity page MUST open in the same browser tab with all configured stations selected
- **AND** an instance-level station URL with an explicit all-stations selection MUST open with all stations
  selected
- **WHEN** the station selection changes
- **THEN** run pagination cursors and selected runs MUST be reset

#### Scenario: Per-station controls in multi-station selection

- **GIVEN** the effective station selection resolves to more than one station
- **WHEN** the station activity header renders
- **THEN** Pause/Resume and Config MUST be disabled with an explanation that a single station is required
- **AND** the paused badge MUST be hidden
- **AND** when the effective selection resolves to exactly one station, including all-stations when the
  instance has one configured station, those controls MUST act on that station
- **AND** run select mode and batch run actions MUST remain available across multi-station results

#### Scenario: Station runs endpoint

- **GIVEN** the console gateway
- **WHEN** the frontend requests the station list or station runs
- **THEN** the gateway MUST expose a station-list endpoint proxying the upstream station listing with
  `station_id`, `station_name` when known, and `paused`
- **AND** it MUST expose an instance-level runs endpoint accepting repeated `station_id` query parameters
  for one or more stations and passing through pagination, sorting, and state filters including `next_cursor`
- **AND** it MUST keep the path-scoped single-station runs endpoint compatible
- **AND** it MUST return `paused` on the runs response only when exactly one station is queried
- **AND** the response MUST include a separate task-only collection for tasks whose `latest_retry_index` is
  null or absent, preserving task ID, state, creation time, failure summary when known, and destination
  station identity when known
- **AND** task-only collection failure MUST be best-effort and MUST NOT fail the run list
- **AND** an instance-level runs request without any `station_id` MUST be rejected as an invalid request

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
- `GET /api/console/instances/{instance_id}/stations` (proxies the upstream station listing; returns
  `station_id`, `station_name` when known, and `paused`)
- `POST /api/console/instances/{instance_id}/stations/{station_id}/pause`
- `POST /api/console/instances/{instance_id}/stations/{station_id}/unpause`
- `POST /api/console/instances/{instance_id}/stations/{station_id}/cancel-all` (cancels every non-terminal
  run of the station; reports per-run outcomes; does not pause the station)
- `POST /api/console/instances/{instance_id}/stations/{station_id}/submissions`
- `GET /api/console/instances/{instance_id}/stations/{station_id}/config`
- `POST /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/cancel`
- `POST /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/republish` (enqueues
  publication for the selected run; relays `202 Accepted` and per-publication queued/current states;
  operator authorized)
- `POST /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/hide?station_id=...`
- `POST /api/console/instances/{instance_id}/tasks/{task_id}/retry`
- `DELETE /api/console/instances/{instance_id}/tasks/{task_id}` (proxies upstream task deletion; supports
  `dry_run=true`; always non-cascade)
- `DELETE /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}` (proxies upstream run
  deletion; supports `dry_run=true`; always non-cascade)
- `GET /api/console/instances/{instance_id}/tasks/{task_id}`
- `GET /api/console/instances/{instance_id}/tasks/{task_id}/runs`
- `GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/tree`
- `GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/artifacts` (relays
  upstream artifact metadata including publication summaries for the selected run)
- `GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/file?path=...`
- `GET /api/console/instances/{instance_id}/runs?station_id=...&limit=...&cursor=...&sort=...&order=...`
  (one or more repeated `station_id` values; returns an invalid-request error when none is supplied)
- `GET /api/console/instances/{instance_id}/stations/{station_id}/runs?limit=...&cursor=...&sort=...&order=...`
  (single-station compatibility endpoint)

### Requirement: Unprepared Tasks In Station Activity

The station activity view SHALL include tasks that have never had a run for the selected station set, including accepted tasks held at admission and tasks that failed before run creation. Run-backed pagination MUST remain unchanged, and task-only activity MUST NOT be represented as synthetic run rows.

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

#### Scenario: Multi-station task-only activity

- **GIVEN** accepted or failed task-only records whose destination stations are in the selected set
- **WHEN** the station activity view is rendered for multiple stations or all stations
- **THEN** task-only records from every selected station appear in the task-only sections above the run table
- **AND** a queued task-only row's paused-admission explanation reflects the paused state of its destination
  station when known
- **AND** task-only rows remain excluded from run cursor pagination and run batch selection
- **AND** the `no stations` state displays no task-only records and issues no runs request
