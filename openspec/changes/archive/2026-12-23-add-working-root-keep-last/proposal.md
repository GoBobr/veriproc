# Proposal

## Why

Working-root retention currently purges every terminal task, run, and working
root older than the station's effective period, while per-station expiration
overrides live in `station.yaml` and there is no central per-station floor.
Operators need one central, validated per-station override table that can both
deviate the retention period and retain the newest N working roots even after
expiration—for example to keep recent run artifacts, preserve post-incident
evidence, or protect low-cadence stations without disabling retention. Rolling
archives already support period deviations and `keep_last` floors; working-root
retention needs equivalent per-station overrides keyed by `station_id`.

## What Changes

- Add an optional `retention.working_roots.overrides` list to instance
  configuration. Each entry identifies a station with `station_id` and MAY set
  a positive `period` and/or a non-negative integer `keep_last`; at least one
  of `period` or `keep_last` MUST be present.
- Resolve effective working-root period per station with precedence: central
  `working_roots.overrides[station_id].period`, then station.yaml
  `retention.period`, then central `retention.working_roots.period`. Station
  `retention.enabled: false` still opts out; orphan sweeping continues to use
  only the central period.
- Resolve effective `keep_last` per destination station from the matching
  override (default `0`, disabled). When `keep_last: N` is active, retain the
  newest `N` eligible terminal tasks for that station by the processing-time
  basis (`created_at`, deterministic `task_id` tie-break), including unexpired
  tasks when computing the floor. Protected tasks retain runs and working roots;
  older expired tasks beyond the floor remain eligible for purge.
- Apply period and `keep_last` overrides consistently in dry-run and real sweeps
  before any purge or cleanup-intent creation. Report expired tasks retained by
  the floor in the existing `skipped` report list with reason `keep_last`; create
  no cleanup intent or deletion audit line for them, and report the station's
  effective period in the existing station summary.
- Validate blank or duplicate `station_id`, invalid/negative override periods,
  empty overrides (neither field), negative `keep_last`, and overrides declared
  without an enabled central working-root policy.
- Update configuration, operations, CLI, and REST API documentation for the
  override schema, period precedence, effective-period reporting, and
  `keep_last` skipped-report reason.

Non-goals: no top-level working-root `keep_last`, no per-override `enabled`
switch (station `retention.enabled: false` remains the opt-out), no run-level or
filename/glob matching, no orphan-root `keep_last` floor, no database migration,
and no new API endpoint, CLI flag, or response field.

## Capabilities

### New Capabilities
_None._

### Modified Capabilities
- `retention`: working-root retention configuration and selection gain
  per-station `working_roots.overrides` with optional `period` and `keep_last`,
  precedence/fallback rules, validation, reporting, and dry-run parity.

## Impact

- **Configuration:** new optional `retention.working_roots.overrides` entries
  `{station_id, period?, keep_last?}`; existing retention blocks remain valid
  unchanged.
- **REST API:** no endpoint or response-schema change; station summaries report
  the resolved effective period and `skipped` entries may include
  `reason: "keep_last"`.
- **CLI:** no command or flag change; `veriproc retention run` renders
  effective periods and `keep_last` skipped tasks through existing output.
- **Console / executor layer:** unchanged.
- **Daemon / retention engine:** per-station period and floor resolution,
  selection filtering, skipped reporting, and structured stdout logging in
  `internal/config` and `internal/retention`; store candidate selection needs a
  bounded newest-terminal-task query.
- **Persistence:** no schema migration; existing task/run/cleanup-intent tables
  remain authoritative.
- **Docs:** update `docs/docs/05-configuration.md`,
  `docs/docs/11-operations.md`, `docs/docs/08-cli.md`, and
  `docs/docs/09-rest-api.md`.
