# Console Specification

## Purpose

This specification defines the VeriProc operator web console and multi-instance dashboard,
converted from the former normative operator-web-console specification chapter
(source document removed; see git history),
with as-built details reflected in `docs/docs/10-web-console.md`. The console is an optional
lightweight web application for monitoring and controlling one or more `veriprocd` instances
through a browser, modeled closely on the S4P operator view: one row per station, compact
execution-slot boxes, and shell-free operator control. Unless informative, all statements
here are normative for implementations claiming operator web console support.

## Requirements

### Requirement: Goals and Scope

The console SHALL provide multi-instance monitoring and operator control capabilities while
acting strictly as a client of the VeriProc control plane.

#### Scenario: Console bypasses nothing

- **GIVEN** the console gateway is deployed
- **WHEN** the console reads or controls VeriProc state
- **THEN** it MUST NOT bypass the REST API by writing directly into the SQLite state store, the station
  configuration root, the working-root filesystem, or scheduler state
- **AND** for task browsing and preview the gateway MAY read the shared filesystem directly only when
  that access is explicitly configured
- **AND** direct writes MUST remain forbidden

**Additional normative rules for this requirement:**

- monitor several `veriprocd` instances on one page
- render one station row per station in each instance block
- render a fixed-width strip of execution boxes per station, with empty slots visible
- show per-station success and failure counters for an operator-selected time interval
- allow authorized operators to pause and unpause a station, submit a task using explicit start and
  end times, cancel a running or queued run, and retry an eligible failed or cancelled task
- open a dedicated task page for a selected non-empty execution box
- browse the selected run working root and quick-view ASCII files and logs without leaving the task page

### Requirement: Three-Layer Architecture

The deployment model SHALL consist of a browser frontend, a console gateway, and one or more
upstream `veriprocd` instances, and the browser MUST communicate only with the console gateway.
- the console gateway SHOULD be implemented in Go
- the frontend SHOULD be a lightweight single-page application (Preact/TypeScript with Vite recommended)
- WebSockets are optional; server-sent events SHOULD be preferred over WebSockets if push semantics are needed

#### Scenario: Responsibilities split

- **GIVEN** the three-layer architecture
- **WHEN** responsibilities are divided
- **THEN** the frontend is responsible for layout, interaction, routing, and fast refresh of already-shaped
  view models
- **AND** the console gateway is responsible for authenticating end users, enforcing role-based
  authorization, storing operator-facing configuration and preferences, polling upstream instance state,
  aggregating station and run metadata into UI-oriented responses, reading working-root trees, logs, and
  previewable files from configured shared-filesystem roots, translating operator actions into authorized
  upstream API calls, and auditing mutating actions
- **AND** each upstream `veriprocd` remains authoritative for its own task, run, job, artifact, and station
  state, and the shared filesystem remains authoritative for working-root file content

#### Scenario: No direct browser access to upstream

- **GIVEN** a browser using the console
- **WHEN** it renders the dashboard
- **THEN** direct browser access to upstream `veriprocd` instances is not required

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

### Requirement: Station Row Rendering

Each station row SHALL render a fixed station label on the left, a strip of a configurable number of
visible execution slots (default 12) with at most one non-empty box per task, and per-interval
success and failure counters on the right. A console-wide `ui.task_order` setting SHALL select the
ordering policy for non-empty task occupants.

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

- **GIVEN** `ui.task_order` is `status_grouped` and visible task occupants (one per task) exist
- **WHEN** they are ordered
- **THEN** the ordering MUST be deterministic and current/actionable work MUST precede ephemeral completed
  history: tasks with running runs, queued or accepted tasks including task-only accepted tasks, failed or
  cancelled tasks still visible, completed tasks within the visibility timeout, then empty slots
- **AND** task occupants within each status group MUST be ordered by task ID descending
- **AND** this ordering MUST be applied before visible-slot truncation so accepted task-only occupancy and
  actionable failures are not hidden behind completed history

#### Scenario: Status-independent task ID ordering

- **GIVEN** `ui.task_order` is `task_id` and visible task occupants include tasks with different statuses
- **WHEN** they are ordered
- **THEN** all non-empty task occupants MUST be ordered by task ID ascending regardless of status, followed
  by empty slots
- **AND** a task changing status MUST NOT change its position relative to other task IDs
- **AND** task-only occupants MUST sort by the same task-ID key as run-backed occupants

#### Scenario: Newest-first task creation ordering

- **GIVEN** `ui.task_order` is `created_at` and visible task occupants have task creation timestamps
- **WHEN** they are ordered
- **THEN** all non-empty task occupants MUST be ordered by task creation time newest first, regardless of status
- **AND** occupants with equal creation timestamps MUST be ordered by task ID ascending
- **AND** retrying a task with a newer run MUST NOT change its position because ordering uses the task creation
  time, not the run creation time
- **AND** empty slots MUST follow all non-empty task occupants

#### Scenario: Missing task timestamps are deterministic

- **GIVEN** `ui.task_order` is `created_at` and a task occupant lacks a task creation timestamp, as may occur
  when the console reads an older upstream summary
- **WHEN** the row is ordered
- **THEN** occupants with timestamps MUST appear first in newest-first order
- **AND** occupants without timestamps MUST follow them, ordered by task ID ascending
- **AND** a task MUST NOT use its run creation time or terminal time as a substitute task creation timestamp

#### Scenario: Ordering preserves visibility and overflow semantics

- **GIVEN** any configured `ui.task_order` mode
- **WHEN** the station row is assembled
- **THEN** hidden-acknowledgment, completed visibility, and latest-run-per-task deduplication MUST be applied
  before ordering
- **AND** the configured ordering MUST be applied before visible-slot truncation
- **AND** the overflow badge MUST continue to count all visible non-empty task occupants beyond the visible
  slot count in every mode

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

#### Scenario: Default grouped order is descending

- **GIVEN** `ui.task_order` is omitted or set to `status_grouped`
- **WHEN** task occupants are ordered within each status group
- **THEN** task IDs MUST appear in descending order while the status-group precedence remains unchanged

### Requirement: Completed Interval Toggle

Each dashboard instance block SHALL offer a completed-runs toggle next to the since date-time picker. When active, completed runs whose terminal timestamp falls within the selected since interval SHALL be shown in the slot rows, ignoring the configured completed-run visibility timeout; when inactive, the timeout applies unchanged.

#### Scenario: Toggle active shows interval completions

- **GIVEN** a station with completed runs whose terminal timestamps are older than the visibility timeout but within the selected since interval
- **WHEN** the completed-runs toggle is active
- **THEN** those completed runs appear in the station slot rows

#### Scenario: Toggle inactive keeps timeout pruning

- **GIVEN** the same station and interval
- **WHEN** the completed-runs toggle is inactive
- **THEN** completed runs older than the visibility timeout do not appear in the slot rows

#### Scenario: Dashboard request carries the completed mode

- **GIVEN** the completed-runs toggle is active
- **WHEN** the instance dashboard is requested
- **THEN** the request carries a completed flag and the gateway prunes completed slots only when their terminal timestamp precedes the request since time, instead of applying the visibility timeout

#### Scenario: Zero timeout disables the toggle

- **GIVEN** `ui.completed_visibility_timeout` is configured as a zero duration
- **WHEN** an instance block is rendered
- **THEN** the completed-runs toggle is disabled and shows a tooltip indicating it is disabled by configuration

#### Scenario: Hidden completions stay hidden

- **GIVEN** a completed run the operator has acknowledged and hidden
- **WHEN** the completed-runs toggle is active and the run's terminal timestamp is within the selected interval
- **THEN** the run still does not appear in the slot rows

### Requirement: Hide Failure Acknowledgment

Hiding a failed run SHALL be an operator acknowledgment action affecting dashboard visibility only.

#### Scenario: Hiding preserves state

- **GIVEN** an operator hides a failed run from the dashboard
- **WHEN** the hide is applied
- **THEN** it MUST remove the run from the station row
- **AND** it MUST NOT delete run records, logs, artifacts, or working-root content from disk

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
  links or buttons for cancel, retry, repeat publication, delete task, delete current run, and refresh when
  authorized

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

### Requirement: Working-Root Tree Browser

The working-root browser SHALL allow browsing only inside the selected run working root.

#### Scenario: Browser contents

- **GIVEN** the task page is open
- **WHEN** the browser is displayed
- **THEN** it MUST show directories, regular files, file size, modification time when known, and a file kind
  hint such as text, log, binary, directory, or unknown
- **AND** it SHOULD start at the working-root top level and make common folders such as `input`, `output`,
  and `logs` easy to reach

#### Scenario: Escaping symlink target is visible but not followed

- **GIVEN** a listed entry is a symlink whose target is outside the selected working root
- **WHEN** the entry is displayed or selected
- **THEN** the browser MUST show the symlink target and indicate that it escapes the working root
- **AND** the browser MUST NOT follow or navigate to that target

### Requirement: Quick-View Pane

The quick-view pane SHALL stay on the task page while the operator browses files, showing inline content
for ASCII or UTF-8 text files including logs, and metadata plus a download action for non-text files.
- the pane SHOULD support lazy loading for large files, a line-wrapping toggle, a fixed-width font, and
  byte- or line-range fetch for logs larger than the inline limit
- the implementation MUST define a maximum inline preview size, with 1 MiB per request recommended

#### Scenario: Preview failure reason

- **GIVEN** a file preview fails because the file is too large, binary, or missing
- **WHEN** the quick-view pane renders
- **THEN** it MUST display a precise reason instead of a blank pane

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

### Requirement: Gateway Configuration

The console gateway SHALL load a dedicated `veriproc.console/v1` configuration file defining HTTP bind
and TLS settings, console-local authentication, managed instances with upstream base URLs and credential
references, per-instance shared-filesystem working-root bases, dashboard defaults including task ordering,
the console SQLite path and migration policy, and optional frontend bundle, session, and audit-retention
settings.

#### Scenario: Secret handling

- **GIVEN** gateway configuration
- **WHEN** upstream bearer tokens are configured
- **THEN** the gateway SHOULD NOT store them in plaintext in SQLite
- **AND** environment variables, file-backed secrets, or an external secret manager are preferred

#### Scenario: Read-only filesystem access

- **GIVEN** configured working-root bases
- **WHEN** the gateway accesses them
- **THEN** it SHOULD have read-only access and SHOULD NOT require write access to those roots

#### Scenario: Console-wide task order

- **GIVEN** gateway configuration using the `ui.task_order` key with a supported value
- **WHEN** the console builds dashboards for its managed instances
- **THEN** the gateway MUST apply that single policy to every managed instance
- **AND** the setting MUST NOT be duplicated inside individual instance entries

#### Scenario: Omitted task order defaults to status grouping

- **GIVEN** a console configuration in which `ui.task_order` is omitted
- **WHEN** the console starts
- **THEN** it MUST use `status_grouped`, preserving the existing dashboard behavior

#### Scenario: Invalid task order rejected

- **GIVEN** a console configuration with an unsupported `ui.task_order` value
- **WHEN** the console loads its configuration
- **THEN** startup validation MUST reject the value with an error naming `task_id`, `created_at`, and
  `status_grouped`

**Additional normative rules for this requirement:**

- dashboard defaults MUST include visible slot count, completed-run visibility timeout, refresh interval,
  station activity page size, and the console page title (browser tab title and top-bar heading,
  default `VeriProc Operator Console`, configurable via the `ui.page_title` key)
- `ui.task_order` MUST accept only `task_id`, `created_at`, and `status_grouped`, and MUST default to
  `status_grouped` when omitted

### Requirement: Console SQLite Data Model

The console database SHALL be distinct from the upstream control-plane database and store only
console-local state, with minimum tables for users (or equivalent subject registry), api_tokens (storing
the effective console role with the authenticated subject; session tables optional), instance_preferences,
hidden_station_runs (or equivalent acknowledgment table), and audit_log.

#### Scenario: Cookie-session CSRF note

- **GIVEN** the console authentication model
- **WHEN** cookie-based sessions are used
- **THEN** mutating endpoints MUST use CSRF protection
- **AND** the reference implementation uses token-based (not cookie-session) authentication, in which case
  the CSRF requirement does not apply

#### Scenario: Console Local Token Table Not Authoritative

- **GIVEN** a gateway configured with an access profile
- **WHEN** the gateway resolves the identity of a console user
- **THEN** the identity is resolved from the access profile and not from the console-local token table

**Additional normative rules for this requirement:**

- when an access profile is configured, the api_tokens table SHALL NOT be the authority for
  authenticating console users, and SHALL NOT be populated from user-supplied token definitions
- optional tables MAY store saved filters, column preferences, or per-user dashboard layout
- the hidden-run table MUST be console-local, identifying target instance, station, task, and retry index,
  recording acting user and timestamp, and allowing the renderer to suppress an acknowledged failed run
  without mutating upstream state

### Requirement: Users and Roles

The console SHALL support exactly two effective user classes: `viewer` (read dashboards, task pages, and
logs) and `operator` (all viewer actions plus submit, pause, unpause, cancel, retry, and hide of failed runs).

#### Scenario: Upstream role mapping

- **GIVEN** the gateway reuses upstream VeriProc bearer tokens
- **WHEN** roles are mapped
- **THEN** backend role `reader` MUST map to console role `viewer` and backend role `operator` to console
  role `operator`
- **AND** the gateway MUST ensure a console `operator` never escalates beyond the configured upstream
  operator permissions

#### Scenario: Password storage

- **GIVEN** local passwords are used
- **WHEN** they are stored
- **THEN** they MUST be salted and hashed, never plaintext
- **AND** token-based or SSO-backed authentication is allowed

### Requirement: Audit Log

Every mutating action initiated from the console SHALL write an audit record containing at minimum timestamp,
acting user, target instance, action type, target station, task, or run as applicable, request payload
summary, and outcome status.

#### Scenario: Structured process log

- **GIVEN** a mutating console action
- **WHEN** it completes
- **THEN** implementations SHOULD also emit a structured process log entry so operator activity is visible
  in the console service log at normal operational log levels

#### Scenario: Upstream mutation failure audited

- **GIVEN** a mutating action fails upstream
- **WHEN** the failure is handled
- **THEN** the console MUST show the upstream error reason when safe to expose
- **AND** it MUST record the failure in the audit log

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

### Requirement: Stable Console Identity

The console gateway SHALL treat `task_id` and `retry_index` as the stable console identity.

#### Scenario: Run-id resolution

- **GIVEN** the reference upstream API exposes some run actions by internal `run_id`
- **WHEN** the gateway needs to call a run-id-scoped upstream operation
- **THEN** it MAY resolve the corresponding `run_id` through `GET /api/v1/tasks/{task_id}/runs` or
  `GET /api/v1/runs?task_id=...` first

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

### Requirement: Upstream Capability Testing

The upstream `veriprocd` capabilities required by the console SHALL be covered by automated unit tests and, where practical, narrow handler-level tests. The upstream test suite MUST verify at minimum the capabilities listed under the additional rules below, and MUST NOT require a live scheduler or live browser; it SHOULD use table-driven service tests, fake stores, and narrow HTTP handler tests.

#### Scenario: Station capability coverage
- **GIVEN** the upstream unit-test suite
- **WHEN** station listing, summary aggregation, retry, pause/unpause, and run-list responses are exercised
- **THEN** paused-state reporting, aggregation counters, authorization enforcement, deterministic ordering, and stable task and retry identity are all verified without a live scheduler

**Additional normative rules for this requirement:**

The upstream test suite MUST verify at minimum:

- station listing and paused-state reporting
- station-summary aggregation for running, queued, completed, failed, and cancelled runs, with completed runs
  never excluded by age
- retry eligibility and retry endpoint behavior
- pause and unpause endpoint behavior and authorization enforcement
- run-list retrieval for a task with deterministic ordering
- stable task and retry identity in every response needed by the console

- the upstream test suite MUST NOT require a live scheduler or live browser
- it SHOULD use table-driven service tests, fake stores, and narrow HTTP handler tests

### Requirement: Gateway Filesystem Access Contract

Working-root browsing and preview SHALL be implemented by the console gateway through direct filesystem
access, not through upstream `veriprocd` API endpoints, and MUST obey containment rules.

#### Scenario: Containment enforcement

- **GIVEN** a file-browser or preview request
- **WHEN** the gateway resolves the target path
- **THEN** the root MUST be the selected run working root only
- **AND** path traversal outside the working root MUST be rejected
- **AND** symbolic links resolving outside the working root MUST be rejected or clearly marked and blocked
  according to policy
- **AND** the gateway SHOULD read from configured working-root bases only, using read-only access

#### Scenario: Preview safety

- **GIVEN** a preview response for a file exceeding the inline limit
- **WHEN** the response is returned
- **THEN** it MUST declare truncation
- **AND** binary files MUST NOT be silently decoded as text

### Requirement: Authorization Enforcement

The console gateway SHALL enforce authorization server-side, even though the frontend hides controls the
current user cannot use.
- `viewer` MAY call dashboard, task, run, tree, file-preview, and station-config endpoints
- `viewer` MUST NOT call pause, unpause, submit, cancel, retry, or hide endpoints
- `operator` MAY call all read endpoints and all mutating endpoints

#### Scenario: Server-side enforcement

- **GIVEN** a viewer-authenticated request to a mutating endpoint
- **WHEN** the gateway processes it
- **THEN** the request MUST be rejected regardless of what the frontend displays

#### Scenario: Viewer Reads Station Config

- **GIVEN** a viewer-authenticated request to the station config endpoint
- **WHEN** the gateway processes it
- **THEN** the request succeeds and the gateway proxies it to the upstream config endpoint

### Requirement: Refresh and Performance

The rules in this requirement are normative and SHALL be satisfied by the implementation.
The dashboard SHOULD feel near-real-time without creating excessive upstream load.
- dashboard polling SHOULD occur every 5 to 15 seconds
- task-detail refresh SHOULD occur every 10 to 30 seconds for state metadata
- logs and file previews SHOULD be loaded on demand
- per-instance gateway caching SHOULD use a short TTL, typically 2 to 5 seconds

#### Scenario: Degraded instance isolation

- **GIVEN** one upstream instance is slow or unavailable
- **WHEN** the dashboard refreshes
- **THEN** a failing instance block MUST NOT block rendering of healthy instances
- **AND** the failing block MUST render as degraded with the last successful refresh time when known

### Requirement: Visual Design Essentials

The UI SHALL be visually sparse and operational rather than decorative, with the required visual properties and recommended palette listed under the additional rules below.

#### Scenario: State distinguishability
- **GIVEN** station rows rendering slots in different lifecycle states
- **WHEN** the dashboard view is displayed
- **THEN** running, waiting, paused, degraded, and unavailable states are clearly distinguishable using high-contrast state colors with a legend available

**Additional normative rules for this requirement:**

Required visual properties:

- dense station rows optimized for scan speed
- high-contrast state colors with a legend available
- consistent box size across the page
- clear distinction between running, waiting, paused, degraded, and unavailable states
- keyboard-accessible menus and dialogs

Recommended palette: empty slot neutral gray, running slot green, waiting slot blue, completed slot light
green, failed slot red, cancelled slot amber, paused station label or badge orange or amber.

### Requirement: Console Gateway Unit Tests

The console gateway unit tests SHALL cover, at minimum, configuration loading and validation
(instances, UI defaults, secret references); authentication/authorization middleware for `viewer` and
`operator`; dashboard aggregation merging upstream station summaries with console-local hidden-run state;
slot rendering model generation including overflow calculation; hide-acknowledgment repository behavior

#### Scenario: Coverage status (known gaps)

- **GIVEN** the current implementation
- **WHEN** coverage is assessed
- **THEN** gateway tests cover configuration, auth/authz for `viewer`/`operator`, dashboard aggregation,
  hidden-run idempotency and suppression, hide-run audit-log emission, filesystem-safety and preview
  behavior, and upstream action dispatch
- **AND** audit-log tests cover only the hide action, not every mutating endpoint (pause/unpause/submit/cancel/retry);
  upstream-client timeout handling and cache invalidation are untested
- **AND** these gaps are tracked as Known Issues

**Additional normative rules for this requirement:**

- gateway tests SHOULD use table-driven coverage with fake upstream clients rather than live `veriprocd`
including idempotent hide requests; audit-log emission for every mutating action; upstream client adapters
including request shaping, timeout handling, and structured error mapping; direct filesystem browsing and
preview handlers with working-root base enforcement; path normalization and containment enforcement; and
response serialization for dashboard, task-detail, tree, and preview endpoints.

- the gateway test suite MAY assume the upstream capabilities of §8.9 exist and are independently
  unit-tested in `veriprocd`

### Requirement: Frontend Unit Tests

The frontend unit tests SHALL cover, at minimum, instance-grid rendering for one, several, and unavailable
instances; station-row rendering for each slot kind and overflow case; role-gated menus so viewers never
see mutating actions and operators do; right-click context-menu behavior on station labels and task boxes;
date-time filter state changes and dashboard refresh requests; task-box click navigation to the task-detail

#### Scenario: Coverage status (known gaps)

- **GIVEN** the current implementation
- **WHEN** frontend coverage is assessed
- **THEN** coverage is thin relative to §8.14.2: instance-grid rendering of degraded instances, task-box
  click navigation, task-page run switching, working-root tree browsing behavior, date-time filter state
  changes, and upstream action failure display are not covered
- **AND** these gaps are tracked as Known Issues

**Additional normative rules for this requirement:**

- frontend tests SHOULD use component-level tests with mocked API responses
page in a new tab or equivalent routed behavior; run selector behavior on the task page; working-root tree
browsing and quick-view pane updates; and user-visible handling of upstream action failures and degraded
refresh states.

- snapshot-only coverage is NOT sufficient without behavioral assertions

### Requirement: Unit Testing Edge Cases

The unit-testing suite SHALL include explicit coverage for these edge cases: a failed run hidden and the
dashboard reloaded; a completed run aging out of visibility while the dashboard remains open; multiple
failed runs for the same task with different `retry_index` values; simultaneous running, queued, completed,
and failed runs in one station row; a hide request repeated for an already hidden run; an operator retrying

#### Scenario: Coverage status (known gaps)

- **GIVEN** the current implementation
- **WHEN** §8.14.3 edge cases are assessed
- **THEN** hidden-run reload and repeated-hide are covered
- **AND** multiple failed runs per task, retrying a still-visible failed task, completion aging-out
  mid-session, and preview exactly at the size limit are not covered

**Additional normative rules for this requirement:**

a failed task whose failed run is still visible in red; one managed instance unavailable while others
continue refreshing normally; preview of a log file exactly at the preview-size limit and just beyond it.

### Requirement: Additional Required Test Coverage

The overall console unit-testing suite SHALL also verify, at minimum, the behaviors listed under the additional rules below.

#### Scenario: Submission dialog validation
- **GIVEN** the submission dialog with start and end time fields
- **WHEN** invalid or inverted start and end times are submitted
- **THEN** the console rejects the request locally before dispatching it upstream

**Additional normative rules for this requirement:**

The suite SHALL also verify, at minimum: submission-dialog request validation
including invalid or inverted start and end times; cancel, retry, pause, unpause, and hide action dispatch
behavior including upstream success and upstream failure cases; file-tree browsing safety including rejection
of path traversal and blocked symlink escape; text-preview behavior for ASCII, UTF-8, binary, truncated, and
oversized files; task-page run switching when a task has multiple runs; cache invalidation and refresh
behavior when upstream state changes between polls; and automatic disappearance of completed runs after the
configured visibility timeout.

### Requirement: Test Isolation

Unit tests SHALL NOT require a live browser, a live scheduler, or a live upstream `veriprocd` process, and
MUST run in isolation using fakes, mocks, or temporary filesystem fixtures.

#### Scenario: Deterministic filesystem fixtures

- **GIVEN** working-root browsing or preview logic is tested
- **WHEN** tests exercise it
- **THEN** they MUST use temporary directories and explicit fixtures so containment and file-kind behavior
  are deterministic

### Requirement: Station Config View

The station activity page SHALL provide a `Config` control in its header, positioned next to the
Pause and Unpause controls, that opens a modal dialog displaying the station's fully resolved
configuration as a read-only, scrollable field.

#### Scenario: Config Button Opens Dialog

- **GIVEN** the station activity page
- **WHEN** the user activates the `Config` control
- **THEN** a modal dialog opens showing the resolved configuration document fetched from the gateway
  config endpoint
- **AND** the dialog is read-only and scrollable, and its content includes the container image
  reference with its version tag

#### Scenario: Freshness Indication

- **GIVEN** the config dialog is open
- **WHEN** the response metadata is rendered
- **THEN** the dialog shows the configuration `content_hash` and `effective_at` so the operator can
  tell whether the view reflects the current daemon startup

#### Scenario: Config Fetch Failure

- **GIVEN** the upstream instance is unavailable or returns an error for the config request
- **WHEN** the dialog is opened
- **THEN** the dialog displays the error reason instead of configuration content

### Requirement: Console Authentication Source

The console gateway SHALL authenticate console users against an access profile shared with the
managed instances, so that a subject recognized by the daemons is recognized by the console with the
same subject name and the same effective role, and SHALL stop accepting console-local token
definitions as an independent credential source once a profile is configured.

#### Scenario: Shared Identity Consistent

- **GIVEN** an access profile shared by a daemon and the console gateway
- **WHEN** the same token authenticates against both
- **THEN** both resolve the same subject and the same effective console role

#### Scenario: Profile Replaces Local Token Definitions

- **GIVEN** a gateway configured with an access profile
- **WHEN** a token that appears only in the gateway's own legacy inline token list is presented
- **THEN** the request is rejected as unauthenticated

### Requirement: Console Identity Introspection

The console gateway SHALL expose an endpoint that reports the effective identity of the calling
principal, returning the subject and the effective console role, and SHALL report an anonymous
subject when the request carries no credential and anonymous browsing is enabled.

#### Scenario: Authenticated Identity Reported

- **GIVEN** a request presenting a valid profile token
- **WHEN** the identity endpoint is called
- **THEN** the response reports the profile subject and the effective console role for the token

#### Scenario: Anonymous Identity Reported

- **GIVEN** a gateway with anonymous browsing enabled
- **WHEN** the identity endpoint is called without a credential
- **THEN** the response reports the reserved anonymous subject and the read-only effective role

#### Scenario: Rejected Credential Reports Rejection

- **GIVEN** a gateway with anonymous browsing enabled
- **WHEN** the identity endpoint is called with a credential that matches no profile entry
- **THEN** the request is rejected as unauthenticated with a message stating that no profile entry
  matches the credential
- **AND** the request is NOT downgraded to an anonymous session

### Requirement: Console Anonymous Browsing

The console gateway SHALL support an anonymous-browsing mode in which requests without a credential
are admitted as a read-only principal on read endpoints, and SHALL never admit an anonymous principal
on a mutating endpoint.

#### Scenario: Anonymous Read Admitted

- **GIVEN** the gateway running in anonymous-browsing mode
- **WHEN** a request without a credential calls a read endpoint
- **THEN** the request is processed and the response contains no secret material

#### Scenario: Anonymous Mutation Rejected

- **GIVEN** the gateway running in anonymous-browsing mode
- **WHEN** a request without a credential calls a mutating endpoint
- **THEN** the request is rejected as unauthenticated with a message stating that a token is required

#### Scenario: Anonymous Browsing Disabled

- **GIVEN** the gateway not running in anonymous-browsing mode
- **WHEN** a request without a credential calls any endpoint subject to authentication
- **THEN** the request is rejected as unauthenticated

### Requirement: Console Invalid Credential Downgrade On Content

A console content request presenting a credential that matches no access-profile entry SHALL be
handled as a request carrying no credential: on a read endpoint it SHALL be admitted as the
anonymous read-only principal when the anonymous-browsing mode is enabled, and it SHALL be
rejected on a mutating endpoint regardless of that mode. Such a content response SHALL carry
the credential-rejection header.

#### Scenario: Invalid Credential Served As Guest On Content Reads

- **GIVEN** the gateway running in anonymous-browsing mode
- **WHEN** a request presenting a credential that matches no profile entry calls a content read
  endpoint
- **THEN** the request is processed as the anonymous read-only principal
- **AND** the response carries the credential-rejection header

#### Scenario: Invalid Credential Rejected On Mutations

- **GIVEN** the gateway running in anonymous-browsing mode
- **WHEN** a request presenting a credential that matches no profile entry calls a mutating endpoint
- **THEN** the request is rejected as unauthenticated with a message stating that a token is required

### Requirement: Console Identity Endpoint Is Strict

The identity endpoint SHALL always reject a credential that matches no access-profile entry,
even when anonymous browsing is enabled, so that an explicit login attempt reports its
failure instead of resolving to a guest session.

#### Scenario: Identity Endpoint Never Downgrades

- **GIVEN** the gateway running in anonymous-browsing mode
- **WHEN** a request presenting a credential that matches no profile entry calls the identity
  endpoint
- **THEN** the request is rejected as unauthenticated with a message stating that no profile entry
  matches the credential

### Requirement: Anonymous Scope Independence

The gateway's anonymous-browsing setting and each managed daemon's anonymous-reader setting SHALL be
independent, each gating only its own surface, so that enabling anonymous access on one surface does
not enable it on the other.

#### Scenario: Scopes Are Independent

- **GIVEN** the gateway running in anonymous-browsing mode while a managed daemon does not allow
  anonymous readers
- **WHEN** the gateway relays a credential-less read to that daemon
- **THEN** the gateway's own anonymous read of console-local content succeeds while the daemon's
  anonymous-read capability remains governed solely by the daemon's own setting

### Requirement: Instance Visibility Filtering

The console gateway SHALL report only those managed instances whose upstream probe succeeds,
hiding instances that are unreachable or whose upstream rejects the gateway's own probe, and
SHALL recompute that set after a successful login. A credential rejection encountered while
fetching an instance's *content* SHALL NOT hide the instance; it SHALL be reported on that
instance's dashboard instead (see "Dashboard Access Denial Reporting").

#### Scenario: Inaccessible Instance Hidden

- **GIVEN** a managed instance whose upstream probe fails
- **WHEN** the instance list is requested
- **THEN** that instance is absent from the returned list

#### Scenario: Instance Appears After Login

- **GIVEN** an instance hidden from an anonymous caller
- **WHEN** the same gateway is queried with a credential that is accepted upstream
- **THEN** the instance is present in the returned list

#### Scenario: Content Rejection Does Not Hide Instance

- **GIVEN** a managed instance whose health probe succeeds but whose content endpoints reject
  the caller's credential
- **WHEN** the instance list is requested
- **THEN** the instance is present in the returned list

### Requirement: Upstream Credential Relay

The console gateway SHALL authenticate each upstream request with the console caller's own
credential when the caller is authenticated, and SHALL fall back to the configured per-instance
service credential (`instances[].token` / `token_env` / `token_file`) when the caller is
anonymous, so that a signed-in operator's upstream rights follow their own profile entry and
the daemon's anonymous-reader setting continues to govern anonymous content reads through the
console.

#### Scenario: Authenticated Caller Credential Relayed

- **GIVEN** a console session authenticated with a profile credential
- **WHEN** the session reads an instance's dashboard
- **THEN** the upstream request carries the caller's credential, not the service credential

#### Scenario: Anonymous Caller Uses Service Credential

- **GIVEN** an anonymous console session and a configured per-instance service credential
- **WHEN** the session reads an instance's dashboard
- **THEN** the upstream request carries the service credential

#### Scenario: Anonymous Caller Without Service Credential Sends None

- **GIVEN** an anonymous console session and no configured service credential
- **WHEN** the session reads an instance's dashboard
- **THEN** the upstream request carries no `Authorization` header

### Requirement: Dashboard Access Denial Reporting

When an instance's content fetch is rejected upstream with `401` or `403`, the console gateway
SHALL return the dashboard with a structured access-denied state and an empty station list
rather than a raw upstream error blob, and the web console SHALL render a permission notice in
that instance's pane — stating that the current session lacks permission — instead of failing
to render. The pane itself SHALL NOT carry its own login button; signing in remains the job of
the top-bar login control.

#### Scenario: Access Denial Reported Structurally

- **GIVEN** an instance whose upstream rejects the caller's credential on the dashboard summary
- **WHEN** the dashboard endpoint is called
- **THEN** the response reports an access-denied status and an empty station array

#### Scenario: Permission Notice Rendered

- **GIVEN** a dashboard response carrying the access-denied state
- **WHEN** the web console renders the instance pane
- **THEN** the pane shows a permission notice naming the instance
- **AND** the pane contains no login button; the top-bar login control remains the way to sign in
- **AND** no unhandled client-side error occurs

#### Scenario: Null Collections Never Crash The Pane

- **GIVEN** any dashboard, tree, or info response whose collection field is `null` or absent
- **WHEN** the web console renders it
- **THEN** the pane renders without a client-side error

### Requirement: Console Login Flow

The console login dialog SHALL accept a credential only, SHALL NOT accept a user-chosen role or
subject, and SHALL determine the effective identity from the server response to the submitted
credential.

#### Scenario: Login Sends Only Credential

- **GIVEN** an unauthenticated console session
- **WHEN** the operator submits the login dialog
- **THEN** only the credential is sent and no role or subject is supplied by the client

#### Scenario: Role Derived From Server

- **GIVEN** a login submission with a valid `operator` credential
- **WHEN** the identity response is received
- **THEN** the console session reflects the role reported by the server, not one chosen by the user

#### Scenario: Invalid Credential Rejected With Message

- **GIVEN** a login submission with an unknown credential
- **WHEN** the identity response is received
- **THEN** the console states that the credential was rejected and remains in the anonymous or
  previous session state

#### Scenario: Rejected Login Dialog Is Dismissible

- **GIVEN** a login submission that was rejected
- **WHEN** the operator dismisses the login dialog
- **THEN** the dialog closes
- **AND** the console continues in its previous session state

### Requirement: Anonymous Console Session

When the gateway is running in anonymous-browsing mode, the console SHALL open directly into a
read-only session over the visible instances, SHALL offer a login control to upgrade in place, and
SHALL NOT present the login dialog as a mandatory first screen.

#### Scenario: Opens Without Login

- **GIVEN** a gateway running in anonymous-browsing mode
- **WHEN** the console is opened with no stored session
- **THEN** the dashboard is presented over the visible instances without requiring a login

#### Scenario: Login Upgrades In Place

- **GIVEN** an anonymous console session
- **WHEN** the operator logs in with an `operator` credential
- **THEN** the session is upgraded without a page reload and the newly visible instances and controls
  become available

#### Scenario: Logout Returns To Anonymous

- **GIVEN** an authenticated console session
- **WHEN** the operator logs out
- **THEN** the session returns to its anonymous or unauthenticated state and operator controls are
  removed

### Requirement: No Console User Management

The console gateway SHALL expose no capability to create, list, modify, or revoke access-profile
entries, so that access management remains a local, out-of-band operation.

#### Scenario: No Profile Mutation Endpoint

- **GIVEN** the gateway running with an access profile configured
- **WHEN** a request targets any console endpoint for creating, modifying, or revoking profile
  entries
- **THEN** no such endpoint is served and the request receives a not-found response

#### Scenario: Mutating Endpoint Does Not Write Profile

- **GIVEN** an operator-authenticated request to any console mutating endpoint
- **WHEN** the request completes
- **THEN** the access profile file is unchanged on disk

### Requirement: Console Page Title

The console webapp SHALL display a configurable page title as its top-bar heading and browser tab
title, sourced from the gateway configuration.

#### Scenario: Configured page title

- **GIVEN** gateway configuration with `ui.page_title` set
- **WHEN** an authenticated or anonymous-browsing user opens the console
- **THEN** the top-bar heading and the browser tab title render the configured value

#### Scenario: Default page title

- **GIVEN** gateway configuration without `ui.page_title`
- **WHEN** the configuration is loaded
- **THEN** the effective page title MUST be `VeriProc Operator Console`

#### Scenario: Page title served with instance list

- **GIVEN** the console gateway
- **WHEN** the frontend requests `GET /api/console/instances`
- **THEN** the response's `ui` object MUST include the effective `page_title` as a string

#### Scenario: Fallback before load

- **GIVEN** the webapp before the instance list has loaded or when the request is unavailable
  (e.g. the login screen of a gateway without anonymous browsing)
- **WHEN** the top bar and tab title are rendered
- **THEN** they display the built-in default `VeriProc Operator Console` until a `page_title`
  value is available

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

### Requirement: Run Republication Action

Operators SHALL be offered repeat-publication for eligible runs; viewers MUST NOT see or invoke it. Actions SHALL support explicit policy, force reason, queued/terminal outcomes, and audit without waiting for copies. The station view SHALL provide group repeat-publish with per-run outcomes; eligible states are `complete`, `failed`, and `finalizing`, while ineligible rows are reported as skipped. Publication-failed runs are identified by `failure_stage`, not execution retry.

#### Scenario: Operator repeats publication
- **GIVEN** an operator viewing a run with validated published outputs
- **WHEN** the operator invokes "repeat publication"
- **THEN** the console calls the gateway republish endpoint, shows accepted/queued states, and refreshes run/artifact state until terminal per-publication outcomes are visible
- **AND** when the run failed at publication, the task/run failure reason identifies the publication failure and the execution retry action is not offered as the recovery path

#### Scenario: Publication recovery returns to active observation
- **GIVEN** an operator viewing a run and task that failed at publication
- **WHEN** an overwrite republish is accepted
- **THEN** the page observes the same run return to `finalizing` and the task to `running` while publication is pending
- **AND** subsequent polling observes either `complete`/`completed` or a return to the publication-failed state without a full page reload

#### Scenario: Operator repeat-publishes selected runs
- **GIVEN** an operator in station select mode with several complete, failed, and finalizing runs selected
- **WHEN** the operator chooses **repeat publish selected**, confirms a policy, and submits
- **THEN** the console invokes the existing per-run republish operation for each eligible selected run and reports accepted and failed outcomes independently without creating a new execution

#### Scenario: Group policy is explicit and safe
- **GIVEN** the group repeat-publish dialog
- **WHEN** the operator chooses `skip`, or chooses force without overwrite and a reason
- **THEN** no request is sent until the required acknowledgement or valid force fields are provided
- **AND** the default policy is `verify`

#### Scenario: Viewer cannot group repeat-publish
- **GIVEN** a viewer session
- **WHEN** the station activity table is rendered
- **THEN** no selection controls or group repeat-publish action are exposed

#### Scenario: Ineligible selection is not silently discarded
- **GIVEN** a selection that includes a running run
- **WHEN** the group repeat-publish dialog is opened
- **THEN** eligible run count and per-run results make clear that the running run was not submitted

#### Scenario: Partial failures remain visible
- **GIVEN** a group request where some runs have no validated publications and others are queued
- **WHEN** the per-run responses arrive
- **THEN** successful runs show queued publication counts and rejected runs show their server error while the dialog remains open
- **AND** accepted work is refreshed through normal polling

#### Scenario: Overwrite requires explicit choice
- **GIVEN** the repeat-publication dialog
- **WHEN** the operator selects overwrite
- **THEN** the request carries the explicit `on_existing: overwrite` policy and the dialog defaults to `verify`

#### Scenario: Skip requires acknowledgement
- **GIVEN** the repeat-publication dialog
- **WHEN** the operator selects skip and confirms that an existing target will be preserved without byte verification
- **THEN** the request carries `on_existing: skip` and later outcomes display `skipped_existing` distinctly from a verified publication

#### Scenario: Force requires reason
- **GIVEN** the repeat-publication dialog
- **WHEN** the operator selects force overwrite without entering a reason
- **THEN** the request is not sent and the operator is asked for a reason

#### Scenario: Viewer cannot repeat publication
- **GIVEN** a viewer session
- **WHEN** the task detail page is rendered
- **THEN** the repeat-publication action is not offered and the gateway endpoint rejects viewer invocation

#### Scenario: Gateway relays stable identity and audits
- **GIVEN** an operator repeat-publication request addressed by `task_id` and `retry_index`
- **WHEN** the gateway handles it
- **THEN** it resolves the upstream run, relays the operation, and writes an audit record containing the outcome

### Requirement: Instance Card Alignment

Dashboard instance cards SHALL align to the left of their grid tracks with consistent 10px outer and inter-card spacing.

#### Scenario: Cards align left

- **GIVEN** the dashboard displays one or more instance cards
- **WHEN** a row has unused horizontal space
- **THEN** each card MUST remain aligned to the left edge of its grid track rather than being centered
- **AND** the grid MUST retain approximately 10px of outer spacing and spacing between cards

### Requirement: Downstream Push Menu

The task-box menu SHALL offer one push action per configured downstream station, with force selection available only in the push dialog.

#### Scenario: Force is selected in the dialog

- **GIVEN** an operator opens a task-box context menu with downstream stations
- **WHEN** the menu is displayed and a downstream push is selected
- **THEN** the menu MUST show one “Push to <station>” action per downstream station and MUST NOT show a separate force action
- **AND** the resulting dialog MUST retain the force checkbox

### Requirement: Binary File Metadata

The quick-view pane SHALL show the size and best-available date for a selected binary regular file.

#### Scenario: Binary metadata is available

- **GIVEN** a selected regular file is identified as binary
- **WHEN** the quick-view pane displays its metadata
- **THEN** it MUST show the file size in bytes
- **AND** it MUST show creation time when the filesystem provides it, otherwise modification time, identifying the date shown

### Requirement: Whole-File Log Search

The console SHALL provide dynamic search across the complete contents of a selected text or log file, with an optional filter mode that limits the result view to matching lines.

#### Scenario: Search defaults to unfiltered log view

- **GIVEN** a text or log file is selected and the filter checkbox is unchecked
- **WHEN** the user enters a non-empty search query
- **THEN** the console MUST search the complete file using a case-insensitive literal substring match and keep the ordinary log preview visible
- **AND** it MUST scroll to the first match in the active search direction and highlight the current match
- **AND** changing the query MUST replace the prior match set with matches for the new query

#### Scenario: Search shows matching lines

- **GIVEN** a text or log file is selected and the user checks the filter checkbox while a non-empty query is present
- **WHEN** search results are displayed
- **THEN** the console MUST search the complete file using a case-insensitive literal substring match, show only matching lines, and highlight each query match
- **AND** results MUST be paginated when more matching lines exist than fit in one result page
- **AND** changing the query MUST replace the prior results with results for the new query

#### Scenario: Toggling filter switches view for the current query

- **GIVEN** a non-empty search query is active for a selected text or log file
- **WHEN** the user changes the filter checkbox state
- **THEN** the console MUST switch between the ordinary log view with match navigation and the filtered matching-lines view for the same query
- **AND** the filter checkbox MUST be positioned to the right of the search field and MUST default to unchecked

#### Scenario: Search is constrained to the working root

- **GIVEN** a search request targets a file path
- **WHEN** the gateway resolves the path
- **THEN** it MUST enforce the same working-root containment as file preview
- **AND** it MUST NOT search through a symlink that escapes the working root

#### Scenario: Search result pages are bounded

- **GIVEN** a search has more matching lines than fit in one response
- **WHEN** a result page is returned
- **THEN** it MUST contain no more than 100 matching lines and MUST respect the configured preview byte limit
- **AND** a matching line that exceeds the remaining byte budget MUST be visibly marked as truncated
- **AND** the continuation MUST advance past the complete source line

### Requirement: Log Search Navigation

The console SHALL let the user move between whole-file search matches while keeping the ordinary log preview visible in unfiltered mode.

#### Scenario: Unfiltered search jumps to a match

- **GIVEN** a text or log file is selected, the filter checkbox is unchecked, and a non-empty query matches content in the file
- **WHEN** the search completes
- **THEN** the pane MUST keep the ordinary log content visible, scroll to the first match in the active search direction, and highlight the match
- **AND** it MUST show the current match's line number in the navigation bar
- **AND** it MUST fetch a bounded preview window around that match rather than loading the complete file into the browser

#### Scenario: Navigation reuses loaded match content

- **GIVEN** an unfiltered search has a bounded preview window containing multiple matching lines
- **WHEN** the user activates `<` or `>` and the target match lies within the currently loaded preview window
- **THEN** the pane MUST move the highlight and scroll position to the target match without requesting another preview window or reloading the log content
- **AND** the navigation bar MUST show the target match's line number

#### Scenario: Navigation fetches a window only when leaving loaded content

- **GIVEN** an unfiltered search has a loaded bounded preview window
- **WHEN** the user activates `<` or `>` and the target match lies outside the currently loaded window
- **THEN** the pane MUST fetch a new bounded preview window around the target match
- **AND** it MUST continue to show the target match's line number and highlight

#### Scenario: Navigation controls are enabled only when matches exist

- **GIVEN** a text or log file is selected and the filter checkbox is unchecked
- **WHEN** the query is empty or no matches are located in the file
- **THEN** the previous (`<`), next (`>`), and `backwards` controls MUST be disabled and visibly grayed out
- **AND** when a non-empty query locates at least one match, those controls MUST be enabled

#### Scenario: Previous and next wrap at file boundaries

- **GIVEN** unfiltered search has located multiple matches in a file
- **WHEN** the user activates `<` or `>`
- **THEN** the pane MUST move to the previous or next match in the active search direction and highlight it
- **AND** navigation MUST wrap from the first to the last match and from the last to the first match when crossing a file boundary

#### Scenario: Backwards reverses search direction

- **GIVEN** unfiltered search has located matches in a file
- **WHEN** the user activates the `backwards` control
- **THEN** the active search direction MUST reverse
- **AND** the pane MUST select the first match encountered from the boundary for the new direction, starting at the bottom of the file for backward search and at the top for forward search
- **AND** subsequent `<` and `>` navigation MUST use the reversed direction

#### Scenario: Clearing search resets navigation

- **GIVEN** unfiltered search has an active query and located matches
- **WHEN** the user activates the clear (`×`) button
- **THEN** the query, match highlight, current line number, and located match state MUST be cleared
- **AND** the navigation controls MUST become disabled

#### Scenario: Match navigation stays inside the working root

- **GIVEN** unfiltered search navigates to a match far into a selected log file
- **WHEN** the gateway serves the bounded window around that match
- **THEN** it MUST enforce the same working-root and escaping-symlink containment as file preview
- **AND** it MUST not read the complete file into memory or return more than the configured preview byte limit

### Requirement: Directional Preview Expansion

The quick-view pane SHALL allow the user to extend a bounded file preview in the direction appropriate to its current mode.

#### Scenario: Load more in head mode

- **GIVEN** the preview is in head mode and later file content remains
- **WHEN** the user activates load more
- **THEN** the pane MUST append the next bounded content window from the file

#### Scenario: Load more in tail mode

- **GIVEN** the preview is in tail mode and earlier file content remains
- **WHEN** the user activates load more
- **THEN** the pane MUST prepend the preceding bounded content window from the file

#### Scenario: Preview windows remain bounded

- **GIVEN** a file is larger than the configured maximum inline preview size
- **WHEN** a preview window is requested or extended
- **THEN** each request MUST remain bounded by the configured maximum inline preview size
- **AND** the pane MUST indicate when no more content is available in the selected direction
