# Spec Delta

## MODIFIED Requirements

### Requirement: List Or Query Tasks
The API MUST provide an operation equivalent to `GET /tasks` supporting filters for destination station, task state, parent task, split group, and force flag, with pagination and deterministic documented ordering (creation timestamp descending by default with a stable tie-breaker such as task identifier). The station filter MUST accept a single `station_id` or repeated `station_id` values for a multi-station query.

#### Scenario: Filter By Station And State
- **GIVEN** tasks for multiple stations and states
- **WHEN** the list endpoint is called with station and state filters
- **THEN** only matching tasks are returned

#### Scenario: Filter By Multiple Stations
- **GIVEN** tasks for several stations
- **WHEN** the list endpoint is called with repeated `station_id` values
- **THEN** only tasks whose destination station is one of the requested stations are returned
- **AND** single `station_id` requests keep their existing behavior

#### Scenario: Deterministic Ordering
- **GIVEN** multiple tasks
- **WHEN** the list endpoint is called
- **THEN** results are ordered by creation timestamp descending with a documented stable tie-breaker

**Additional normative rules for this requirement:**

**Implementation status.** The implemented list supports `station_id` (repeatable for multiple stations), `state`, `parent_task_id`, `split_group_id`, `force`, `limit`, and `cursor` (the `missing` filter for tasks whose runs lack a given state is available through the CLI/console path). Window overlap/containment, creation-timestamp range, parent-run reference, and canonical-run-presence filters are not implemented.

### Requirement: List Or Query Runs
The API MUST provide an operation equivalent to `GET /runs` and SHOULD provide `GET /tasks/{task_id}/runs` for task-scoped listing. Supported filters SHOULD include task identifier, station identifier (single or repeated `station_id`), run state, and canonical classification. The API MUST support pagination with deterministic ordering (creation timestamp descending by default, tie-broken by `(task_id, retry_index)`). Run summaries SHOULD include `executor_type` when known.

#### Scenario: Filter Runs By Task
- **GIVEN** runs belonging to multiple tasks
- **WHEN** runs are listed filtered by task identifier
- **THEN** only that task's runs are returned

#### Scenario: Filter Runs By Multiple Stations
- **GIVEN** runs belonging to several stations and tasks
- **WHEN** runs are listed with repeated `station_id` values
- **THEN** only runs whose destination station is one of the requested stations are returned
- **AND** sorting and cursor pagination apply to the combined multi-station result set
- **AND** single `station_id` requests keep their existing behavior

#### Scenario: Executor Type In Summary
- **GIVEN** a run with a known executor
- **WHEN** run summaries are listed
- **THEN** `executor_type` appears in the summary

**Additional normative rules for this requirement:**

**Implementation status.** The implemented list supports filtering by task, one or more repeated `station_id` values, and state. The `retry_index`, station-revision, canonical-classification, fingerprint, terminal-timestamp-range, and scheduler-identifier filters are not implemented; retry and canonicality classifications are exposed on run detail instead.
