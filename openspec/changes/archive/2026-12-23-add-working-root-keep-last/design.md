# Design

## Context

See `proposal.md` for motivation. Current working-root retention is configured by
`retention.working_roots` (`enabled`, `period`, `basis`) and optional per-station
`station.yaml` `retention` fields (`period`, `enabled`). A station sweep computes the
effective period/cutoff via `effectiveWorkingPeriod`, loads expired tasks via
`RetentionTaskCandidates`, and purges eligible terminal tasks together with runs and
working roots through durable cleanup intents. Active/non-terminal tasks are reported
in the existing `skipped` report list. Rolling-archive retention already has `period`
and `keep_last` overrides per filename glob, but working-root retention has no central
per-station override list.

## Goals / Non-Goals

**Goals:**

- Add a central, validated `retention.working_roots.overrides` list keyed by
  `station_id` with optional `period` and `keep_last` deviations.
- Define deterministic effective-period resolution and keep-newest-N floor semantics,
  applied identically to dry-run and real sweeps without changing cleanup intent,
  worker, or persistence contracts.
- Keep selection efficient for small `N` and visible through existing report/CLI
  representations.

**Non-Goals:**

- No top-level working-root `keep_last` default; no orphan-root floor or override.
- No per-override `enabled` field; station `retention.enabled: false` remains the
  opt-out source.
- No run-level floor, filename/glob matching, or time-window override.
- No database migration, new API field, new CLI flag, or console/executor change.

## Decisions

### Schema shape: list keyed by explicit `station_id`

Extend `WorkingRootsRetention` with an optional list:

- `overrides: [{station_id, period, keep_last}]` where `station_id` is non-empty and
  unique (case-sensitive after trimming), `period` is optional and must parse as a
  positive duration when present, `keep_last` is optional and must be non-negative
  when present, and each entry sets at least one of `period` or `keep_last`.
- `keep_last: 0` explicitly disables the floor for that station; stations without an
  override or with omitted `keep_last` use `0`. Omitted `period` falls back through
  the existing period resolution chain described below.
- Reject blank/duplicate `station_id`, invalid override `period`, negative
  `keep_last`, empty entries (neither field), and any override list when central
  `retention.working_roots` is absent or disabled. Validation errors identify the
  indexed override field under `retention.working_roots.overrides`.

Rationale: an explicit list mirrors `rolling_archives.<id>.retention.overrides`,
gives unambiguous validation paths and duplicate detection, and avoids YAML map key
quirks. Alternative considered: map keyed by station ID (`overrides: {watch: {period:
2d, keep_last: 3}}`); rejected because the requested shape names `station_id` and list
entries are easier to validate and evolve. Alternative considered: adding `period`
and `keep_last` to `station.yaml` `retention`; rejected to keep the new centralized
policy surface in instance config and avoid expanding station config/hash shape. A
top-level working-root `keep_last` was rejected because it would need a separate
orphan-root interpretation and was not requested.

### Effective period resolution

For each evaluated station, resolve the expiration period in this order:

1. Matching `retention.working_roots.overrides[station_id].period`, when present.
2. Station.yaml `retention.period`, when present and enabled.
3. Central `retention.working_roots.period`.

Station `retention.enabled: false` always opts the station out even when a central
override sets `period` or `keep_last`. Central `retention.working_roots.enabled:
false` disables the whole working-root scope. Orphan working-root sweeping continues
to use only the central period and is not affected by per-station overrides. The
resolved effective period feeds both the task expiration cutoff and the existing
`StationReport.Period` field in dry-run and real reports. Rationale: the central
override table is an instance-level operator override and must win over station-local
periods to make central configuration effective; precedence is explicit and tested,
while station opt-out remains authoritative.

### Floor selection semantics

For each evaluated station with `keep_last: N > 0`:

- Eligible terminal tasks are tasks in `completed`/`failed`/`cancelled` with no
  non-terminal run (the existing retention eligibility definition).
- Order all eligible terminal tasks for the station newest-first by processing-time
  `created_at` (`DESC`), with `task_id DESC` as deterministic tie-breaker. The newest
  `N` tasks are protected regardless of expiration. Because all eligible terminal tasks
  participate, unexpired tasks consume floor slots; active/non-terminal tasks remain
  skipped for activity and do not consume slots.
- Protected tasks are excluded from purge selection, so their runs and working roots
  remain intact and no cleanup intent is created for them. Expired protected tasks
  (`created_at <= cutoff` for the station's effective period) are reported; unexpired
  tasks are simply retained by the period as before.
- `keep_last: 0`/absent and station `enabled: false` preserve existing behavior. The
  `--station` filter applies the same effective period and floor only to the requested
  station.
- Floor protection is point-in-time at sweep selection. `PurgeTasksForRetention` keeps
  its transaction-time eligibility revalidation, but tasks created after selection do
  not retroactively change the selected set.

Rationale: "keep the last N tasks" is most intuitive when the newest N eligible
terminal tasks are counted across all ages. Alternative considered: applying `keep_last`
only to already-expired candidates; rejected because a quiet station would then retain
a protected task that is not actually among its newest N tasks once newer tasks exist.

### Store selection without migration

Extend the retention task query path with a bounded floor selection:

- Add a store method that accepts `stationID`, `cutoff`, and `keepLast` (or returns
  selected expired tasks plus activity skips and floor-kept expired tasks).
- For `keepLast > 0`, find up to `N` newest eligible terminal task IDs for the station
  using the existing task/run terminal-state predicates with `ORDER BY created_at DESC,
  task_id DESC LIMIT N`. Exclude those IDs from the expired candidate set; continue to
  load runs only for expired candidates and skipped older active tasks.
- Return floor-kept tasks (at minimum IDs/station/timestamps) separately so the service
  can append `SkippedItem{StationID, TaskID, Reason: "keep_last"}` without enabling
  deletion. No schema or migration is needed; existing state predicates and indexes are
  reused, and the floor query is bounded by `N`.

### Reporting, logging, and CLI/API reuse

Use the existing `Report.Skipped`/`StationReport.Skipped` contract instead of adding a
new `working_root_kept` report field. Expired tasks retained only because of the floor
get `reason: "keep_last"` in both dry-run and real reports; active skips keep their
existing reasons. `StationReport.TasksSelected` counts selected tasks for removal and
`StationReport.Skipped` includes activity skips plus floor skips; `StationReport.Period`
contains the resolved effective period with override precedence. The CLI already renders
the skipped table and JSON/YAML pass through the report, so no CLI/API schema change is
required. Log a structured stdout skip event (`reason=keep_last`), but write no
`retention.log` deletion line and enqueue no cleanup intent. This mirrors how active
skips are reported while keeping deletion audit lines tied to actual queued removals.

### Validation and compatibility

Add `Overrides []WorkingRootRetentionOverride` to `config.WorkingRootsRetention` with
`yaml:"overrides,omitempty"` and a value type containing `StationID string`,
`Period string`, and `KeepLast *int`. Extend `validateRetention` to validate override
fields and active central scope; extend `effectiveWorkingPeriod` to resolve the central
override period before station/central periods. Existing configs without overrides
remain behavior-compatible. No changes are needed to `ValidateStationRetention`,
scheduler activation, cleanup intents, or worker behavior because overrides only require
an already-active central `working_roots` block.

## Risks / Trade-offs

- **[Risk] Central override period silently shadows station.yaml `retention.period`.**
  → Document precedence explicitly, report the resolved effective period in the station
  summary, and test both override and fallback cases.
- **[Risk] Busy stations may see floor protection protect fewer expired tasks than
  expected.** → Document that the floor is the newest `N` eligible terminal tasks across
  all ages, so unexpired tasks count; operators wanting more history should raise the
  floor or period.
- **[Risk] Newest-N eligibility query can scan task/run rows for high-volume stations.**
  → Bound the query with `LIMIT N` and terminal-state predicates; keep `N` small and
  validate non-negative values; add store/service tests for ordering and bounded output.
- **[Risk] Point-in-time selection race with newly created tasks.** → Same trade-off as
  existing retention sweeps; purge transaction still revalidates eligibility and
  safety, while the floor is intentionally evaluated per sweep snapshot.
- **[Risk] Consumers may assume `skipped` only contains active reasons.** → Additive
  `keep_last` reason is documented in configuration/CLI/API/operations docs and covered
  by report/CLI tests.
- **[Risk] Rolling back to an older binary with overrides present in YAML.** → Remove
  `retention.working_roots.overrides` before downgrading; no persisted state or data
  migration is involved.

## Migration Plan

No database or runtime migration is required. Deploy the updated daemon and add
`retention.working_roots.overrides` entries as needed; absent overrides preserve current
behavior. To roll back, remove the overrides from `instance.yaml` (older binaries do not
understand the new config block) and restart; existing tasks, runs, cleanup intents, and
retention logs are unaffected.
