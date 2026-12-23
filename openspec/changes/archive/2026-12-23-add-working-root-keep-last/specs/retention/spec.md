# Spec Delta

## ADDED Requirements

### Requirement: Working-root retention overrides
Instance config MAY declare `retention.working_roots.overrides` as a list of
`{station_id, period, keep_last}` entries. `station_id` MUST be non-empty and
unique; `period`, when present, MUST be a positive duration; `keep_last`, when
present, MUST be a non-negative integer; each entry MUST set at least one of
`period` or `keep_last`. Overrides MUST be rejected when central
`retention.working_roots` is absent or disabled.

#### Scenario: Valid per-station overrides parsed
- **GIVEN** `retention.working_roots` enabled with a positive period and
  overrides for `watch` with `period: 2d` and `keep_last: 3`, `camsp` with
  `period: 14d` only, and `s_ich` with `keep_last: 2` only
- **WHEN** instance configuration validation runs
- **THEN** validation succeeds and each override exposes its configured fields

#### Scenario: Blank or duplicate station_id rejected
- **GIVEN** a working-root override with an empty `station_id` or two overrides
  naming the same `station_id`
- **WHEN** instance configuration validation runs
- **THEN** validation fails with a diagnostic identifying `station_id`

#### Scenario: Invalid override period rejected
- **GIVEN** a working-root override whose `period` is zero, negative, or
  unparseable
- **WHEN** instance configuration validation runs
- **THEN** validation fails with a diagnostic identifying `period`

#### Scenario: Invalid override keep_last rejected
- **GIVEN** a working-root override whose `keep_last` is negative
- **WHEN** instance configuration validation runs
- **THEN** validation fails with a diagnostic identifying `keep_last`

#### Scenario: Empty override rejected
- **GIVEN** a working-root override naming a station but setting neither
  `period` nor `keep_last`
- **WHEN** instance configuration validation runs
- **THEN** validation fails with a diagnostic requiring `period` or
  `keep_last`

#### Scenario: Overrides require enabled central working_roots
- **GIVEN** `retention.working_roots.overrides` configured while central
  `retention.working_roots` is absent or has `enabled: false`
- **WHEN** instance configuration validation runs
- **THEN** validation fails with a diagnostic requiring central working-root
  retention to be enabled

### Requirement: Working-root period override
A matching `retention.working_roots.overrides` entry with `period` MUST define
the station's effective working-root period for task expiration, taking
precedence over station `retention.period` and central
`retention.working_roots.period`. An omitted override period MUST fall back to
station `retention.period`, then central period. Station `retention.enabled:
false` MUST still opt out, and orphan sweeping MUST use the central period only.

#### Scenario: Override period applies to task cutoff
- **GIVEN** central working-root period `10d`, station `watch` override
  `period: 2d`, one 5-day-old terminal task and one 1-day-old terminal task
- **WHEN** retention runs
- **THEN** the 5-day-old task is selected for removal and the 1-day-old task is
  kept

#### Scenario: Period falls back through station then central config
- **GIVEN** an override for `camsp` without `period`, station `camsp` with
  `retention.period: 5d`, and another override without `period` for a station
  without station retention period, with central period `10d`
- **WHEN** retention evaluates each station
- **THEN** `camsp` uses `5d` and the station without a station override uses
  `10d`

#### Scenario: Central override period takes precedence over station period
- **GIVEN** station `watch` declaring `retention.period: 5d` and central
  override `{station_id: watch, period: 2d}`
- **WHEN** retention runs
- **THEN** `watch` uses the `2d` central override period for task expiration

#### Scenario: Station opt-out still wins over central override
- **GIVEN** station `keep` declaring `retention.enabled: false` and central
  override `{station_id: keep, period: 1d, keep_last: 1}`
- **WHEN** retention runs
- **THEN** no task, run, or working root for `keep` is removed

#### Scenario: Orphan sweep uses central period only
- **GIVEN** central period `10d`, station override `period: 1d`, and an
  unreferenced 5-day-old directory under `working_root_base`
- **WHEN** retention runs
- **THEN** the 5-day-old orphan directory is not removed because orphan
  sweeping uses the central `10d` period

#### Scenario: Station report shows effective period
- **GIVEN** station `watch` with central override `period: 2d`
- **WHEN** a dry-run or real retention sweep runs
- **THEN** the station summary reports the effective period `2d` alongside
  selected and skipped counts

### Requirement: Working-root keep_last floor
For each station with effective `keep_last: N > 0`, retention MUST retain the
newest `N` eligible terminal tasks for that station even when expired, ordered
by the processing-time `created_at` basis with deterministic `task_id`
tie-breaking. All eligible terminal tasks count toward the floor, including
unexpired tasks; active or non-terminal tasks do not consume floor slots.
Protected tasks retain their runs and working roots.

#### Scenario: Old expired tasks beyond floor removed
- **GIVEN** station `watch` with `keep_last: 2` and four expired eligible
  terminal tasks with distinct creation times
- **WHEN** retention runs
- **THEN** the two newest tasks, runs, and working roots are retained and the
  two oldest tasks are purged with cleanup intents

#### Scenario: Unexpired tasks consume floor slots
- **GIVEN** station `watch` with `keep_last: 2`, two unexpired eligible
  terminal tasks, and two expired eligible terminal tasks
- **WHEN** retention runs
- **THEN** the two unexpired tasks occupy the floor and both expired tasks are
  eligible for removal

#### Scenario: keep_last zero or absent disables floor
- **GIVEN** a station with no `keep_last` override or an override with
  `keep_last: 0` and expired eligible terminal tasks
- **WHEN** retention runs
- **THEN** all expired eligible tasks are selected for removal as before

#### Scenario: Active tasks do not consume floor slots
- **GIVEN** station `watch` with `keep_last: 1`, a newer active task, and an
  older expired eligible terminal task
- **WHEN** retention runs
- **THEN** the active task remains skipped for activity and the expired
  terminal task occupies the floor and is retained

#### Scenario: Stations apply independent floors
- **GIVEN** stations `watch` and `camsp` with `keep_last: 1` and
  `keep_last: 3` respectively and multiple expired terminal tasks each
- **WHEN** retention runs without a station filter
- **THEN** each station retains only its own configured newest task count

#### Scenario: Period and keep_last combine per station
- **GIVEN** station `watch` with override `period: 2d` and `keep_last: 2`
  plus expired tasks beyond the newest two
- **WHEN** retention runs
- **THEN** expiration uses the `2d` cutoff, the newest two eligible terminal
  tasks are retained by the floor, and older expired tasks are removed

#### Scenario: Orphan sweep is unaffected by station floors
- **GIVEN** an expired unreferenced directory under `working_root_base` and a
  station with a `keep_last` override
- **WHEN** retention runs
- **THEN** orphan-root selection remains governed by the central working-root
  period and is not protected by station `keep_last`

### Requirement: Working-root keep_last reporting
Expired tasks retained by a working-root `keep_last` floor MUST appear in the
retention report `skipped` list with `station_id`, `task_id`, and
`reason: keep_last` for both dry-run and real sweeps. They MUST NOT create
cleanup intents or deletion audit lines, and the station summary MUST count them
as skipped rather than selected or removed.

#### Scenario: Protected expired task reported as skipped
- **GIVEN** an expired eligible task retained only because of a station
  `keep_last` floor
- **WHEN** a dry-run or real retention sweep runs
- **THEN** the report lists the task in `skipped` with reason `keep_last`, no
  cleanup intent is created for it, and no deletion audit line is written

#### Scenario: Dry-run and real sweep agree on floor selection
- **GIVEN** a station with `keep_last` and a mix of expired eligible tasks
- **WHEN** dry-run and real sweeps run against the same task set
- **THEN** both reports select the same expired tasks for removal and report
  the same tasks as skipped with reason `keep_last`

#### Scenario: CLI shows keep_last skipped tasks
- **GIVEN** a retention report containing a task skipped with reason
  `keep_last`
- **WHEN** `veriproc retention run` renders the report
- **THEN** the skipped listing includes the station, task identifier, and
  `keep_last` reason
