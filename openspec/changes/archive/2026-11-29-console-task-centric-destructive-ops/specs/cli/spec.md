# Spec Delta

## MODIFIED Requirements

### Requirement: Cancel Command

`cancel` SHALL request cancellation of a run through the API, mapping to `POST /tasks/{task_id}/runs/{retry_index}/cancel`, and MUST NOT contact the scheduler directly. It MUST accept a task-scoped run reference and MAY accept `--reason`, `--yes`, `--quiet`, or output-format flags. It MUST additionally accept a station-scoped sweep mode: when invoked with `--station STATION_ID` instead of a run reference, it requests cancellation of every non-terminal run of that station through the same per-run cancellation API.

#### Scenario: Request vs completed
- **GIVEN** a cancellation accepted while the run is not yet terminal
- **WHEN** output is rendered
- **THEN** the accepted-request state is clearly distinguished from a completed `cancelled` state

#### Scenario: Already-terminal target
- **GIVEN** a cancellation request for a run already terminal
- **WHEN** the server responds
- **THEN** the CLI surfaces the server response, creates no additional side effect, and handles repeated requests idempotently where the API supports it

#### Scenario: Station sweep cancels only non-terminal runs

- **GIVEN** `cancel --station STATION_ID --yes` for a station with runs in running, queued, and terminal
  states
- **WHEN** the sweep runs
- **THEN** a cancellation request is issued for each non-terminal run through the per-run cancellation
  endpoint
- **AND** terminal runs are skipped without error
- **AND** a run observed terminal during the sweep is reported as skipped, not failed

#### Scenario: Station sweep confirmation

- **GIVEN** `cancel --station STATION_ID` without `--yes`
- **WHEN** invoked with standard input a terminal
- **THEN** a y/N confirmation prompt appears identifying the station and the number of non-terminal
  runs about to be cancelled (listed beforehand via the read-only run-list call), defaulting to no,
  and confirming proceeds with the sweep while declining aborts without issuing any cancellation
- **WHEN** invoked with standard input not a terminal and no `--yes`
- **THEN** the command refuses with a usage error requiring `--yes`
- **AND** the sweep MUST NOT pause or otherwise change the station's state

#### Scenario: Reason passthrough

- **GIVEN** `cancel` invoked with `--reason TEXT`, single-run or sweep
- **WHEN** each cancellation request is issued
- **THEN** the reason is included in that request's payload

#### Scenario: Sweep outcome reporting

- **GIVEN** a station sweep with per-run outcomes
- **WHEN** output is rendered
- **THEN** per-run outcomes are listed, distinguishing cancellation request accepted, cancellation
  completed, already terminal, and failed with the server-provided reason
- **AND** a per-run failure MUST NOT abort the sweep
- **AND** the command's exit code reflects the worst per-run outcome under the standard exit code model

#### Scenario: Empty sweep

- **GIVEN** `cancel --station STATION_ID --yes` for a station with no non-terminal runs
- **WHEN** invoked
- **THEN** the command reports that there is nothing to cancel, issues no cancellation requests, and
  exits successfully

**Additional normative rules for this requirement:**

Output MUST distinguish cancellation request accepted from cancellation completed, showing the current run state and, when available, scheduler cancellation request state, active job, and timestamps. The command MUST surface invalid state transitions, unsupported cancellation, reconciliation in progress, authorization failures, dependency failures, and not-found responses, preserving the server error code and mapping it to the appropriate exit code. In station-sweep mode the command MUST obtain its run list from the API's run-list endpoint scoped to the station, follow the API's pagination, and issue one cancellation request per non-terminal run; the station sweep MUST NOT pause the station or otherwise change station state.

### Requirement: Cancel Confirmation Policy

Because cancellation is state-changing, the CLI SHALL ask for confirmation by default when standard input is a terminal; automation MUST be able to bypass the prompt with a documented flag such as `--yes`. When standard input is not a terminal and no explicit confirmation flag is supplied, the CLI MUST require `--yes`. The policy applies identically to single-run cancellation and station-sweep cancellation.

#### Scenario: Interactive prompt by default

- **GIVEN** `cancel` with standard input a terminal and no `--yes`
- **WHEN** invoked
- **THEN** a confirmation prompt appears identifying the run reference (with current state when
  available from the resolution lookup), or for a sweep the station identifier and non-terminal run
  count, and reading a non-affirmative answer or end-of-input aborts without issuing any
  cancellation request

#### Scenario: Non-interactive without flag

- **GIVEN** `cancel` with standard input not a terminal and no `--yes`
- **WHEN** invoked
- **THEN** the command refuses with a usage error instructing the caller to pass `--yes`

#### Scenario: Yes flag bypasses the prompt

- **GIVEN** `cancel --yes`
- **WHEN** invoked with or without a terminal on standard input
- **THEN** no confirmation prompt appears and the cancellation request(s) are issued directly

#### Scenario: No local state marking
- **GIVEN** any cancellation outcome
- **WHEN** output is produced
- **THEN** run state comes exclusively from API responses; the CLI never marks a run cancelled itself

**Additional normative rules for this requirement:**

The prompt SHOULD identify the run reference (or the sweep scope and run count), current state when available, and a concise warning that cancellation is a request that may not stop execution immediately, and MUST NOT imply that cancellation deletes tasks, runs, jobs, logs, working roots, artifacts, or provenance. A declined or aborted confirmation MUST produce no cancellation request and exit successfully. The CLI MUST NOT locally mark a run as cancelled and SHOULD warn when finalization, publication, downstream routing, or scheduler state may still be in progress per the server response.
