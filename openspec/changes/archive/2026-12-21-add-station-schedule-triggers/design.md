# Design

## Context

See `proposal.md` for motivation and `specs/schedule-triggers/spec.md` for the
normative behavior.

Current state that shapes the approach:

- Stations are loaded from `station.yaml` by `internal/stations/loader.go`,
  validated in `ReadDefinition`, hashed into immutable station revisions, and
  exposed through the station config view. There is no `triggers` field yet.
- `cmd/veriprocd/main.go` starts background loops (dispatcher, publisher,
  reconciler, idempotency sweeper) as goroutines with a shared cancellation
  context. A scheduler loop fits that pattern.
- Tasks are created by `internal/tasks.Service.Submit`, which resolves the
  station revision, builds canonical routing content, applies idempotency, and
  inserts the task in a transaction. The REST API and retry/downstream paths
  reuse the same domain services.
- Run preparation in `internal/runs` freezes the station execution context and
  computes the processing fingerprint. A forced task (`force: true`) skips the
  duplicate-fingerprint failure in `PrepareRun`; otherwise the fingerprint
  includes the station revision, manifest, window, force flag, declared
  execution, and declared joborder.
- Executors already accept `JobDescription.Args` and `JobDescription.Environment`
  for both local and SLURM/container modes, and the runtime injects a reserved
  `VERIPROC_*` contract.
- SQLite migrations are embedded in `internal/store/migrations` and are
  additive. `station_controls` holds pause state; station retirement is already
  a flag on `station_revisions`.
- There is no cron parser dependency in `go.mod`.
- An external watcher station (ADPP TCE `watch`) is the first intended
  consumer: it already declares `inputs: []`, `outputs: []`,
  `joborder.format: none`, `mode: local`, and `downstream: mode task_out`, and
  is currently triggered by a host crontab calling the CLI with a derived
  window. It will migrate to declared triggers without daemon changes specific
  to that station.

## Goals / Non-Goals

**Goals:**

- Generic, station-declared cron triggers (seconds-first grammar with 5-field
  shorthand) that produce ordinary tasks through the existing control plane.
- Deterministic slot-derived windows with an optional generic span/offset rule.
- Crash-safe slot idempotency on `(station_id, trigger_id, slot)` and persisted
  watermarks with generic overlap and missed-slot policies.
- Trigger-scoped args/env and runtime provenance variables without changing
  the executor interface.
- Additive persistence and API changes that preserve existing data and
  non-triggered behavior/fingerprints.

**Non-Goals:**

- New executor types or container-specific trigger settings; execution mode
  and container configuration remain station-level.
- Live reload of station or trigger configuration; loading still happens at
  daemon startup, so trigger edits require a restart.
- A new REST endpoint to create/edit/run triggers, a new CLI subcommand, or
  console UI for schedules.
- Multi-daemon leader election; the deployment model remains one daemon per
  SQLite instance, with database constraints protecting against accidental
  duplicate firing.
- Migrating external watcher scripts or host crontabs in this repository
  (documentation only).
- Replaying all missed slots; `missed` is deliberately limited to `skip` or a
  single catch-up.

## Decisions

1. **Trigger configuration lives in `station.yaml` and the station revision.**
   Add a `triggers` list to `stations.Definition` with fields `id`, `schedule`,
   `window` (`span`, `end_offset`), `force` (pointer bool defaulting to true),
   `concurrency` (`skip|allow`, default `skip`), `missed` (`skip|once`, default
   `skip`), `args`, and `env`. Validation runs in `ReadDefinition` and rejects
   duplicates, invalid cron expressions, invalid durations/windows, invalid
   enums, and reserved `VERIPROC_` env keys. Because triggers are part of the
   hashed definition, editing one yields a new station revision and old tasks
   keep their revision. The resolved definition already flows through the
   station config endpoint, so triggers become visible there without a new
   endpoint.
   - Alternative: a separate `triggers.yaml` or instance-level scheduler
     config. Rejected because the trigger is a property of the station that
     owns the executable, downstream declarations, and revision lifecycle.

2. **Cron parser: add `github.com/robfig/cron/v3` with optional seconds.**
   Parse with a parser that requires minute/hour/dom/month/dow and accepts an
   optional leading seconds field (`SecondOptional`), evaluated in UTC. This
   accepts both 5-field standard cron and 6-field seconds-first expressions
   without a custom parser. Validation parses the expression and requires it
   to produce a next slot at second precision. Schedule strings are rejected
   if they have fewer than 5 or more than 6 fields or invalid field values.
   - Alternative: write a small parser in-house. Rejected because next-slot
     computation for ranges, steps, and month/day combinations is subtle and a
     maintained parser is safer and testable.

3. **Scheduler package and loop.** Add `internal/triggers` with a `Service`
   that holds the store, station registry, task creation path, clock, and
   logger. A daemon goroutine ticks at a small fixed interval (for example
   250ms–1s, or aligned to the nearest due slot) and evaluates all triggers of
   active, non-paused, non-retired stations. Each evaluation computes due
   slots from the persisted watermark, applies the missed and concurrency
   policies, and creates tasks. A trigger error is logged and skipped; it
   never stops the loop. Clock is injectable for deterministic tests.
   - Alternative: spawn a per-trigger goroutine/timer. Rejected because the
     number of triggers is small and a single scan keeps watermark persistence
     and pause/retirement checks in one transaction-friendly place.

4. **Window derivation.** For a slot `S`:
   - If no window rule is declared: `[prev(S), S)` where `prev(S)` is the
     cron-previous slot from the same schedule.
   - Otherwise: `[S - end_offset - span, S - end_offset)`.
   All times are UTC and truncated to second precision. `span > 0` and
   `end_offset >= 0`; the derived window must satisfy `end > start`. The
   default previous slot is computed from the schedule; if the schedule cannot
   produce a previous slot the trigger is invalid. The resulting window is
   stored on the ordinary task record and flows through the existing manifest,
   runtime env, and fingerprint logic.
   - Alternative: make the task window optional for scheduled tasks. Rejected
     because the task/run model, fingerprint, and runtime env contract all
     assume a window; deterministic derivation keeps everything uniform.

5. **Task creation and slot idempotency.** Extend `tasks.SubmitInput` and
   `TaskRecord` with `ScheduleTriggerID` and `ScheduledSlot` (keeping the
   existing logging-only `TriggerID` field distinct, or renaming that field
   internally to avoid confusion). Trigger-created routing content includes
   these provenance fields so task hashes are distinct. Add a store-level
   trigger-slot ledger (`trigger_slots`) with a unique constraint on
   `(station_id, trigger_id, slot)` and a per-trigger watermark
   (`trigger_state`). Task creation for a due slot executes in one transaction
   that inserts the task (and trigger provenance) and records the slot outcome
   (`created` with task id, or `skipped_overlap` without a task) while
   advancing the watermark. An existing slot record is a no-op. The existing
   `force` flag is set from the trigger (default true) and is passed to the
   task so run preparation bypasses the duplicate-fingerprint failure, but
   slot uniqueness is enforced independently.
   - Alternative: reuse the generic idempotency record alone. Rejected
     because idempotency records have a TTL and are not a durable slot ledger
     for watermarks and skipped outcomes.
   - Alternative: let the scheduler call the HTTP API. Rejected: in-process
     domain call avoids auth/transport coupling and allows an atomic
     task-and-slot transaction.

6. **Watermarks and missed-slot semantics.** `trigger_state` stores the last
   evaluated slot per `(station_id, trigger_id)`. On first observation it is
   initialized to the latest slot at or before now without creating a task.
   On each pass, due slots are slots in `(watermark, now]`. For `missed: skip`
   all due slots are discarded and the watermark moves to the latest due slot;
   for `missed: once` only the latest due slot is processed and earlier slots
   are discarded. A slot processed normally and the watermark update commit
   together. Paused/retired stations advance the watermark without creating
   tasks. Deleted trigger tasks do not refire because the watermark remains
   past the slot even if the task or slot history is retained independently.
   - Alternative: store only the last fired slot. Rejected because skipped
     slots would be re-evaluated and could be misclassified as missed after
     restart.

7. **Concurrency policy.** Before creating a task for a due slot, `skip` checks
   whether any earlier task from the same trigger is still non-terminal
   (accepted, preparing/running/finalizing, or any implementation state not in
   the terminal set). If so, the slot is recorded as `skipped_overlap` and the
   watermark advances. `allow` skips this check. The check targets the same
   trigger, matching ordinary cron-job overlap semantics; different triggers
   are independent.

8. **Trigger args/env and runtime provenance.** During run preparation, if the
   task has trigger provenance, look up the trigger in the station revision's
   frozen trigger configuration. Append trigger `args` after
   `execution.args`; merge trigger `env` over `execution_env` (trigger overrides
   instance env; runtime `VERIPROC_*` contract injected last wins). Values
   participate in station context resolution and are included in the frozen
   execution context. Runtime env gains `VERIPROC_TRIGGER_ID` and
   `VERIPROC_TRIGGER_SLOT` only for triggered runs. Fingerprint computation
   includes a conditional trigger-parameters block only when trigger
   provenance/parameters are present so pre-existing non-triggered
   fingerprints and runs are not reinterpreted.
   - Alternative: encode per-run flags in task `client_metadata` only.
     Rejected because the runtime contract needs explicit, documented
     variables and executors need first-class args/env without client-side
     interpretation.

9. **Persistence migration.** Add one additive migration:
   - `station_revisions.declared_triggers` TEXT NOT NULL DEFAULT '' to carry
     the frozen trigger snapshot for run preparation.
   - `tasks.trigger_id` TEXT NULL and `tasks.scheduled_slot` TIMESTAMP NULL for
     provenance.
   - `trigger_state` table keyed by `(station_id, trigger_id)` with
     `last_evaluated_slot` and `updated_at`.
   - `trigger_slots` table with unique `(station_id, trigger_id, slot)`,
     outcome, nullable task_id, and timestamps.
   Existing rows get NULL/default values and remain valid. Slot task_id is a
   reference for audit/display without cascade-deleting the ledger row; the
   watermark prevents re-firing. API task wire types add optional
   `trigger_id` and `scheduled_slot` fields; CLI/console need no new calls.

10. **Watcher example (documentation only).** Document in
    `docs/docs/06-stations.md` that a watcher-style station can declare
    `triggers` with a seconds-first schedule and generic window rule (for
    example a 14-day span ending one day before the slot), and that manual
    scans remain ordinary task submissions. No watcher-specific fields or
    code paths enter the scheduler.

## Risks / Trade-offs

- [Multiple daemon processes accidentally connected to one SQLite DB] → The
  unique slot constraint plus transactional watermark/task insert prevents
  duplicate tasks; the unsupported multi-daemon model is documented and
  existing single-node limitations still apply.
- [Seconds-first cron ambiguity with other cron dialects] → Accept only 5 or
  6 fields with fixed order and reject others; document UTC and seconds-first
  explicitly in station docs and validation errors.
- [Sub-minute schedules create task/run volume] → Scheduler enforces the
  generic `concurrency: skip` default and `missed: skip` default; operators can
  choose longer schedules. No hard-coded minimum interval is imposed.
- [Trigger args/env changing behavior without revision change] → Trigger
  config is part of the station revision hash; resolved trigger parameters are
  frozen into run execution context and included in fingerprint computation.
- [Fingerprint contract drift for existing runs] → Include trigger-only
  fingerprint fields conditionally; tests assert non-triggered fingerprint
  payloads are unchanged.
- [Pausing/retiring stations loses scheduled work] → Policy is explicit:
  paused/retired slots are skipped and watermark advances; operators can submit
  a manual task or unpause before the next slot.
- [Migrations on existing deployments] → Additive columns/tables with default
  values; migration test covers a pre-change database with tasks/runs and no
  trigger state.

## Migration Plan

1. Add the additive SQL migration and store repository methods; verify a
   database created before the change migrates with unchanged existing
   records.
2. Extend station definitions/loader/validation and revision serialization;
   existing stations without triggers remain unchanged.
3. Wire trigger params and provenance env into run preparation and the task
   service/API; keep non-triggered behavior and fingerprints identical.
4. Add the scheduler loop and enable it in `veriprocd`; existing deployments
   have no triggers until station YAML adds them, so the loop is a no-op until
   configured.
5. Rollback: older code ignores the additive columns/tables; stop the daemon,
   revert to the previous binary, and leave or drop trigger state tables only
   during a maintenance window if desired.

## Open Questions

None blocking. Implementation may choose exact scheduler tick cadence and
helper package boundaries without changing the normative behavior.
