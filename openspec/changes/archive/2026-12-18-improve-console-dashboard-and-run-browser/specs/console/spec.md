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

## ADDED Requirements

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

The console SHALL provide dynamic, paginated search across the complete contents of a selected text or log file.

#### Scenario: Search shows matching lines

- **GIVEN** a text or log file is selected and the user enters a non-empty search query
- **WHEN** search results are displayed
- **THEN** the console MUST search the complete file using a case-insensitive literal substring match, show only matching lines, and highlight each query match
- **AND** results MUST be paginated when more matching lines exist than fit in one result page
- **AND** changing the query MUST replace the prior results with results for the new query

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
