# schedule-triggers Specification

## Purpose

Allows station definitions to declare time-based triggers so the daemon can
create ordinary tasks on a cron schedule with deterministic windows,
idempotent slot handling, and generic execution policies.

## Requirements

### Requirement: Station schedule trigger declaration

A station definition MAY declare a list of schedule triggers. Each trigger
MUST have a unique non-empty `id` within the station and a valid schedule.
Optional fields are window `span` and `end_offset`, `force` defaulting to
true, `concurrency` defaulting to `skip`, `missed` defaulting to `skip`,
and optional `args` and `env` maps. Invalid trigger definitions MUST reject
the station revision, and trigger configuration is part of the station
revision content.

#### Scenario: Valid triggers accepted

- **GIVEN** a station definition with two uniquely identified triggers and
  valid schedules, windows, and policies
- **WHEN** the station definition is validated and loaded
- **THEN** the station revision is accepted and the triggers are included in
  the station configuration view

#### Scenario: Duplicate trigger identifier rejected

- **GIVEN** a station definition declaring two triggers with the same `id`
- **WHEN** the station definition is validated
- **THEN** validation fails and the station revision is rejected

#### Scenario: Invalid trigger setting rejected

- **GIVEN** a station definition with an unknown concurrency policy, a
  non-positive window span, or a trigger environment key using the reserved
  `VERIPROC_` prefix
- **WHEN** the station definition is validated
- **THEN** validation fails with a diagnostic naming the offending trigger

#### Scenario: Trigger edit produces a new station revision

- **GIVEN** a loaded station revision with one trigger
- **WHEN** the trigger schedule or its passthrough parameters are edited and
  the station is reloaded
- **THEN** a distinct station revision is created and existing tasks remain
  bound to their original revision

### Requirement: Cron schedule with optional seconds

Schedule expressions MUST be evaluated in UTC. The canonical form is six
whitespace-separated fields ordered seconds, minutes, hours, day of month,
month, and day of week. A five-field expression MUST be accepted as
equivalent to the same expression with seconds set to zero. Fields MUST
support wildcards, lists, ranges, and steps. Invalid syntax, unsupported
field counts, and out-of-range values MUST be rejected. The finest supported
resolution is one slot per second.

#### Scenario: Seconds-first expression produces sub-minute slots

- **GIVEN** a trigger schedule `*/10 * * * * *`
- **WHEN** the next slot is computed after a timestamp at 10 seconds
- **THEN** the next slot is at 20 seconds and subsequent slots are ten
  seconds apart

#### Scenario: Five-field expression defaults seconds to zero

- **GIVEN** a trigger schedule `0 16 * * *`
- **WHEN** the next slot is computed on a day before 16:00 UTC
- **THEN** the next slot is 16:00:00 UTC on that day

#### Scenario: Invalid schedule rejected

- **GIVEN** a trigger schedule with four fields, seven fields, or an
  out-of-range seconds value
- **WHEN** the station definition is validated
- **THEN** validation fails and the trigger is rejected

### Requirement: Slot-derived task window

A due slot MUST produce the task processing window deterministically. When
no window rule is declared, the window starts at the previous slot and ends
at the current slot. When `span` and `end_offset` are declared, the window
starts at the slot minus `end_offset` minus `span` and ends at the slot
minus `end_offset`. Window bounds MUST be UTC at second resolution, `span`
MUST be positive, `end_offset` MUST be non-negative, and the resulting end
MUST be strictly after the start.

#### Scenario: Default window uses previous slot interval

- **GIVEN** a trigger scheduled hourly with no window rule
- **WHEN** the slot at 2026-12-21T16:00:00Z is processed
- **THEN** the created task window starts at 2026-12-21T15:00:00Z and ends at
  2026-12-21T16:00:00Z

#### Scenario: Declared span and offset derive lookback window

- **GIVEN** a trigger declaring span `336h` and end offset `24h`
- **WHEN** the slot at 2026-12-21T16:00:00Z is processed
- **THEN** the created task window starts at 2026-12-06T16:00:00Z and ends at
  2026-12-20T16:00:00Z

#### Scenario: Invalid window rule rejected

- **GIVEN** a trigger whose declared span is zero or negative, whose offset
  is negative, or whose derived window end is not after its start
- **WHEN** the station definition is validated
- **THEN** validation fails with a diagnostic naming the window rule

### Requirement: Daemon schedule trigger loop

The daemon MUST run a schedule evaluation loop alongside other background
loops. For each due slot of an active station trigger it MUST create an
ordinary task through the regular lifecycle, including stations with no
inputs. Paused and retired stations MUST NOT receive triggered tasks, and
elapsed paused slots MUST be skipped while advancing the watermark. A trigger
error MUST NOT stop other triggers or existing loops.

#### Scenario: Due slot creates ordinary task

- **GIVEN** an active station trigger whose next slot has arrived
- **WHEN** the scheduler evaluates the trigger
- **THEN** one task is created for the station with the derived window and
  proceeds through normal run preparation and dispatch without any CLI call

#### Scenario: Station without inputs can be triggered

- **GIVEN** an active station that declares no inputs and no outputs
- **WHEN** its trigger slot arrives
- **THEN** the scheduler creates a task and the station executable is launched
  using the normal working-root and runtime environment contract

#### Scenario: Paused station suppresses triggered tasks

- **GIVEN** a paused station with a trigger whose slot arrives
- **WHEN** the scheduler evaluates the trigger
- **THEN** no task is created, the watermark advances past the slot, and no
  catch-up task is created when the station is later unpaused

#### Scenario: Trigger failure does not stop other work

- **GIVEN** one trigger evaluation returns an error
- **WHEN** the scheduler continues its pass
- **THEN** other due triggers are still evaluated and existing background
  loops remain running

### Requirement: Trigger slot idempotency and provenance

A trigger MUST create at most one task per station, trigger identifier, and
slot. Slot uniqueness MUST be enforced atomically with task creation and
survive restarts and crashes so repeated evaluation never duplicates a task.
A triggered task MUST record trigger identifier and scheduled slot as
immutable provenance. Default `force: true` bypasses the duplicate-fingerprint
guard during run preparation but MUST NOT bypass slot idempotency.

#### Scenario: Restart does not duplicate a slot task

- **GIVEN** a slot whose task was created and whose slot record was committed
- **WHEN** the daemon restarts and evaluates the same slot again
- **THEN** no second task is created and the existing task remains unchanged

#### Scenario: Force does not bypass slot idempotency

- **GIVEN** a trigger with force enabled and a slot that already created a
  task
- **WHEN** the same slot is evaluated again
- **THEN** the slot idempotency check prevents creating a second task

#### Scenario: Different triggers may share a slot timestamp

- **GIVEN** two triggers on the same station that are due at the same
  timestamp
- **WHEN** both slots are processed
- **THEN** each trigger creates its own task because slot identity includes
  the trigger identifier

#### Scenario: Trigger provenance is persisted on the task

- **GIVEN** a task created by trigger `scan` for slot
  2026-12-21T16:00:00Z
- **WHEN** the task is read from persistence
- **THEN** its trigger identifier `scan` and scheduled slot
  2026-12-21T16:00:00Z are present as immutable task fields

### Requirement: Trigger concurrency policy

A trigger's `concurrency` policy MUST control overlap for that trigger. With
`skip`, the default, the scheduler MUST NOT create a new task when any
earlier task created by the same trigger is not yet in a terminal state; the
skipped slot MUST be recorded without creating a task and MUST NOT be
retried later. With `allow`, the scheduler MUST create a task for every due
slot regardless of earlier active tasks from the same trigger.

#### Scenario: Overlapping slot is skipped

- **GIVEN** a trigger with concurrency `skip` whose earlier triggered task is
  still accepted, preparing, running, or finalizing
- **WHEN** the next slot becomes due
- **THEN** no new task is created and the slot is recorded as skipped for
  concurrency

#### Scenario: Overlap allowed creates concurrent tasks

- **GIVEN** a trigger with concurrency `allow` and an earlier active
  triggered task
- **WHEN** the next slot becomes due
- **THEN** a second task is created for the same station and trigger

#### Scenario: Next slot runs after terminal completion

- **GIVEN** a trigger with concurrency `skip` whose previous triggered task
  has reached a terminal state
- **WHEN** the next slot becomes due
- **THEN** the scheduler creates a new task for that slot

### Requirement: Missed slot policy

The scheduler MUST use a persisted per-trigger watermark to identify missed
slots. On first observation past slots MUST NOT fire and the watermark MUST
initialize without tasks. For slots elapsed while down or paused, `missed:
skip` (default) MUST discard all missed slots and wait for the next slot;
`missed: once` MUST create at most one task for the most recent missed slot
using its derived window and discard earlier slots.

#### Scenario: Fresh trigger does not backfill history

- **GIVEN** a newly configured trigger with a schedule that would have
  produced many past slots
- **WHEN** the scheduler observes the trigger for the first time
- **THEN** no historical tasks are created and the next due slot is the
  first slot after observation

#### Scenario: Missed skip waits for next slot

- **GIVEN** a trigger with `missed: skip` whose last evaluated slot was
  before a daemon outage
- **WHEN** the daemon restarts after several slots elapsed
- **THEN** no task is created for the elapsed slots and the next task is
  created at the next future slot

#### Scenario: Missed once creates only the latest missed slot

- **GIVEN** a trigger with `missed: once` whose last evaluated slot was
  before an outage spanning three slots
- **WHEN** the daemon restarts
- **THEN** exactly one task is created for the most recent of the missed
  slots with that slot's derived window and earlier missed slots are skipped

### Requirement: Trigger execution arguments and environment

For triggered runs, trigger `args` MUST follow station `execution.args` and
trigger `env` MUST merge over instance `execution_env`, rejecting reserved
`VERIPROC_` keys. Values MUST follow station context resolution, be frozen
into execution context, and contribute to the processing fingerprint.
Arguments MUST be passed literally without shell interpretation.

#### Scenario: Trigger args follow station args

- **GIVEN** a station declaring execution args `--station` and a trigger
  declaring args `--soft`
- **WHEN** a run is prepared for a task created by that trigger
- **THEN** the executable receives `--station` followed by `--soft`

#### Scenario: Trigger environment overrides execution environment

- **GIVEN** instance execution environment key `SCAN_MODE` set to `strict`
  and a trigger environment setting `SCAN_MODE` to `scheduled`
- **WHEN** a run is prepared for that trigger
- **THEN** the process environment contains `SCAN_MODE=scheduled` while other
  execution environment entries remain available

#### Scenario: Reserved trigger environment rejected

- **GIVEN** a trigger declaring an environment entry named
  `VERIPROC_WINDOW_START`
- **WHEN** the station definition is validated
- **THEN** validation fails naming the reserved key

#### Scenario: Trigger values participate in processing fingerprint

- **GIVEN** two otherwise identical station runs where only the trigger
  environment value differs
- **WHEN** their processing fingerprints are computed
- **THEN** the fingerprints differ because resolved trigger parameters are
  part of the frozen execution context

### Requirement: Trigger runtime provenance variables

Triggered runs MUST receive `VERIPROC_TRIGGER_ID` and
`VERIPROC_TRIGGER_SLOT` in their runtime environment containing the task's
trigger identifier and slot timestamp. Non-triggered runs MUST NOT receive
those variables. Runtime contract variables MUST never be overridden by
station or trigger environment entries.

#### Scenario: Runtime provenance variables distinguish triggered runs

- **GIVEN** one run created by trigger `scan` at slot
  2026-12-21T16:00:00Z and one manually submitted run
- **WHEN** both processes start
- **THEN** the triggered process environment contains `VERIPROC_TRIGGER_ID`
  and `VERIPROC_TRIGGER_SLOT` with those values, and the manual run
  environment does not contain those variables

### Requirement: Trigger provenance in task and config views

Task summary and detail representations MUST include `trigger_id` and
`scheduled_slot` when the task was created by a trigger, and MUST omit them
or represent them as empty when the task was manually or otherwise created
without a trigger. The station configuration endpoint MUST expose the
station's validated trigger declarations as part of the configuration view.
Existing API fields, filters, CLI commands, and console behavior MUST
continue to work unchanged.

#### Scenario: Triggered task exposes provenance

- **GIVEN** a task created by trigger `scan` at slot
  2026-12-21T16:00:00Z
- **WHEN** the task is queried through the task summary or detail API
- **THEN** the response includes `trigger_id` set to `scan` and
  `scheduled_slot` set to the slot timestamp

#### Scenario: Manual task has no trigger provenance

- **GIVEN** a task submitted through the normal task submission endpoint
- **WHEN** the task is queried through the task summary or detail API
- **THEN** `trigger_id` and `scheduled_slot` are absent or empty

#### Scenario: Station config view includes triggers

- **GIVEN** a station definition with a valid `triggers` list
- **WHEN** the station configuration endpoint is queried
- **THEN** the returned configuration includes the trigger declarations with
  their schedules and policies

### Requirement: Trigger scheduler state persistence

The store MUST persist per-trigger watermarks and evaluated slot outcomes,
including created task identifiers and skipped-overlap outcomes. Recording a
created slot and its task MUST commit atomically. Migrations MUST be additive
and preserve existing tasks, runs, and station revisions. Deleting a task
MUST NOT cause its evaluated slot to fire again.

#### Scenario: Created slot and task commit together

- **GIVEN** a scheduler evaluation that creates a task for a due slot
- **WHEN** the transaction commits
- **THEN** both the task record and the slot record referencing that task are
  persisted, or neither is persisted if the transaction fails

#### Scenario: Overlap-skipped slot is recorded

- **GIVEN** a due slot skipped because the trigger concurrency policy is
  `skip` and a prior triggered task is active
- **WHEN** the scheduler advances the watermark
- **THEN** a slot record with the skipped concurrency outcome is persisted
  without a task identifier

#### Scenario: Existing database migrates cleanly

- **GIVEN** an existing database with tasks, runs, and station revisions and
  no trigger state
- **WHEN** the new migration is applied
- **THEN** pre-existing records remain queryable and unchanged and trigger
  state tables exist with no rows

#### Scenario: Deleted task does not re-fire its slot

- **GIVEN** a task created by a trigger slot whose task is later deleted by
  an operator
- **WHEN** the scheduler evaluates triggers after the deletion or after a
  restart
- **THEN** the deleted task's slot is not recreated
