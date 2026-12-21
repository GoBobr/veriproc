# Proposal

## Why

VeriProc can already execute arbitrary station scripts, optionally in a
container, with durable task/run history and `task-out.yaml` downstream
routing, but it has no built-in time-based trigger. Scheduled stations such
as an input watcher must rely on an external host crontab that calls the CLI
or REST API, derives task windows and submission flags itself, and coordinates
its own idempotency. This puts scheduling outside the control plane, makes
scheduled work invisible as a first-class part of station configuration, and
forces every deployment to reimplement window computation, overlap handling,
and missed-tick policy.

## What Changes

- Add an optional `triggers:` list to `station.yaml`. Each trigger declares a
  unique `id`, a cron `schedule` (seconds-first 6-field, with 5-field
  shorthand), an optional generic task-window rule (`span` and `end_offset`),
  and generic execution policies: `force` (default `true`), `concurrency`
  (`skip` default, or `allow`), `missed` (`skip` default, or `once`), plus
  optional passthrough `args` and `env`.
- Run a scheduler loop inside `veriprocd` alongside the dispatcher,
  reconciler, and publisher. On each due cron slot it creates a normal task
  for the station through the regular task/run lifecycle; the station script
  is executed by the normal executor with no CLI invocation involved.
- Derive the task window from the slot: by default the interval since the
  previous slot; when declared, `[slot - end_offset - span, slot - end_offset)`.
- Enforce trigger slot idempotency on `(station_id, trigger_id, slot)` in the
  database atomically with task creation. Persist trigger watermarks and
  slot outcomes so daemon restarts never duplicate tasks and missed-slot
  policy is deterministic. `force: true` bypasses the existing duplicate
  fingerprint guard in run preparation, never trigger slot idempotency.
- Persist trigger provenance on tasks (`trigger_id`, `scheduled_slot`) and
  expose it additively in task representations. Inject
  `VERIPROC_TRIGGER_ID` and `VERIPROC_TRIGGER_SLOT` for triggered runs; append
  trigger `args` to `execution.args` and merge trigger `env` over
  `execution_env` with the existing `VERIPROC_` reservation rules.
- Update station configuration docs, architecture docs, and the data-model
  reference.

No new CLI command or console feature is required for the first cut;
existing manual submission and API behavior are unchanged.

## Capabilities

### New Capabilities
- `schedule-triggers`: station-declared cron triggers, seconds-first schedule
  grammar, slot-derived task windows, daemon scheduler loop, slot idempotency
  and persistence, overlap and missed-slot policies, trigger provenance and
  passthrough parameters, and additive visibility of trigger metadata.

### Modified Capabilities
_New trigger behavior is routed through the new `schedule-triggers`
capability. Existing norms in `architecture`, `domain-model`, `persistence`,
`api`, and `station-config` remain authoritative and unchanged; the change is
additive to station definitions, task representations, runtime environment,
and persistence schema._

## Impact

- **REST API**: additive optional `trigger_id` and `scheduled_slot` fields on
  task representations when a task was created by a schedule trigger; the
  existing station config endpoint naturally includes the new `triggers`
  section. No new endpoints or filters.
- **CLI**: no new commands required; thin-client behavior and existing output
  modes are preserved.
- **Console**: no required code changes; existing views tolerate additive
  task fields.
- **Executor layer**: no new executor types. Existing `local`,
  `slurm-native`, and `slurm-docker` executors receive trigger args/env via
  the existing job description and runtime environment contract.
- **Daemon**: new background scheduler loop wired in `cmd/veriprocd`, new
  `internal/triggers` package, station loader/config-view support in
  `internal/stations`, and task preparation parameter merging in
  `internal/runs`.
- **Persistence**: new migration adding trigger configuration snapshot,
  trigger watermark/slot ledger tables, and nullable task provenance columns.
- **Dependencies**: add a Go cron expression parser supporting an optional
  seconds-first field.
- **Docs**: update `docs/docs/06-stations.md`, `docs/docs/02-architecture.md`,
  and `docs/docs/14-data-model-reference.md`.
