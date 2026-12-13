# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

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
- `GET /api/console/instances/{instance_id}/stations/{station_id}/runs?limit=...&cursor=...&sort=...&order=...`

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
