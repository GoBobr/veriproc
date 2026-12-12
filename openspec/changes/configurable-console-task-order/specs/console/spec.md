# Spec Delta

## MODIFIED Requirements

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
- **AND** task occupants within each status group MUST be ordered by task ID ascending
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

### Requirement: Gateway Configuration

The console gateway SHALL load a dedicated configuration file (`veriproc.console/v1` schema) defining
HTTP bind address and TLS settings, console-local authentication sources, the list of managed instances
with per-instance upstream base URL and credentials reference, per-instance shared-filesystem working-root
base, dashboard defaults including task ordering, console SQLite database path and migration policy, and
optional frontend bundle directory, session settings, and audit-retention settings.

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