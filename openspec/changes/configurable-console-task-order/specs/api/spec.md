# Spec Delta

## MODIFIED Requirements

### Requirement: Station Status And Summary Endpoints

The rules in this requirement are normative and MUST be satisfied by the implementation.
The API SHOULD expose station status and pause control for operator tooling (required when the operator web console is supported).

#### Scenario: Station Listing
- **GIVEN** configured stations
- **WHEN** `GET /api/v1/stations` is called
- **THEN** each entry includes identity, display name when known, and paused state

#### Scenario: Station Summary Contents
- **GIVEN** a station with activity in the requested interval
- **WHEN** the station summary endpoint is called with `since`
- **THEN** running and queued counts, success and failure counters, non-empty slot occupants, and an authoritative refresh timestamp are returned

#### Scenario: Slot Occupant Identity
- **GIVEN** a run-backed slot occupant in a station summary
- **WHEN** a client identifies its run
- **THEN** it uses `task_id` and `retry_index`, not the internal `run_id`

#### Scenario: Accepted Task Without Run Occupies Queue
- **GIVEN** an accepted task for a station that has never had a run
- **WHEN** the station summary is requested
- **THEN** the task contributes one queued occupant with `kind=queued`, `task_id`, and `state=accepted`
- **AND** the occupant has no `run_id` or `retry_index`
- **AND** the task contributes to `queued_count` exactly once

#### Scenario: Run-backed occupant carries task creation time

- **GIVEN** a run-backed slot occupant whose task has a creation timestamp
- **WHEN** the station summary is requested
- **THEN** the occupant includes `task_created_at` with that task record's UTC creation timestamp
- **AND** the value is identical for repeated retries of the same task
- **AND** the value is distinct from both the run creation timestamp and the run terminal timestamp

#### Scenario: Task-only occupant carries task creation time

- **GIVEN** an accepted task without a run occupying a station summary slot
- **WHEN** the station summary is requested
- **THEN** the occupant includes `task_created_at` with that task record's UTC creation timestamp
- **AND** it still has no `run_id`, `retry_index`, or `terminal_at`

**Additional normative rules for this requirement:**

The reference implementation exposes `GET /api/v1/stations`, `GET /api/v1/stations/summary?since=...`, `GET /api/v1/stations/{station_id}/summary?since=...`, `POST /api/v1/stations/{station_id}/pause`, `POST /api/v1/stations/{station_id}/unpause`, and `GET /api/v1/tasks/{task_id}/runs`.
Station list responses MUST include station identity, display name when known, and paused state.
Station summary responses MUST include station identity, paused state, running and queued counts, success and failure counters for the caller-supplied interval, visible non-empty slot occupants, and an authoritative refresh timestamp.
Run-backed slot occupants MUST include stable task-scoped run identity through `task_id` and `retry_index`, including an explicit zero for r0; implementations MAY additionally include an internal `run_id` for compatibility, but clients MUST NOT treat it as the conceptual run identity.
Task-only queued occupants MUST include `kind=queued`, `task_id`, and `state=accepted`, and MUST omit `run_id`, `retry_index`, and `terminal_at`. Clients MUST use task-scoped endpoints for these occupants and MUST NOT construct a run reference from them.
Every extended slot occupant MUST include `task_created_at` as an additive field sourced from the task record represented by `task_id`, not from the current run. The field MUST use the same timestamp representation and UTC normalization as other API timestamps.
`queued_count` MUST count accepted tasks without a run plus runs in the queued or dispatching states represented by the implementation, without double-counting a task represented in both populations.
Success and failure counters MUST retain their documented execution/run-based semantics; task-only admission failures do not silently increment them.