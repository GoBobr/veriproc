# Tasks

## 1. Persistence and schema

- [x] 1.1 Add additive SQL migration `0007_schedule_triggers.sql` with `station_revisions.declared_triggers`, nullable `tasks.trigger_id` and `tasks.scheduled_slot`, `trigger_state`, and `trigger_slots` (unique on station/trigger/slot), and verify fresh and pre-change database migration tests cover Requirement: Trigger scheduler state persistence, Scenario: Existing database migrates cleanly.
- [x] 1.2 Implement store repositories for trigger watermarks and slot outcomes, including idempotent slot insertion and transactional task+slot commit in one transaction; verify store tests cover Requirement: Trigger scheduler state persistence, Scenarios: Created slot and task commit together and Overlap-skipped slot is recorded.
- [x] 1.3 Update `docs/docs/14-data-model-reference.md` with the new columns and tables and verify the documentation tests pass (`go test ./docs/...`).

## 2. Station trigger configuration and cron grammar

- [x] 2.1 Add `Trigger`, `TriggerWindow`, and related types to `internal/stations/loader.go` and include `triggers` in definition validation, revision hashing/declared-trigger snapshot, and config view; verify loader/config-view tests cover Requirement: Station schedule trigger declaration, Scenarios: Valid triggers accepted, Duplicate trigger identifier rejected, Invalid trigger setting rejected, Trigger edit produces a new station revision, Requirement: Trigger execution arguments and environment, Scenario: Reserved trigger environment rejected, and Requirement: Trigger provenance in task and config views, Scenario: Station config view includes triggers.
- [x] 2.2 Add `github.com/robfig/cron/v3` with an optional-seconds UTC parser plus next/previous slot computation and validation in a new `internal/triggers/schedule.go`; verify unit tests cover Requirement: Cron schedule with optional seconds, Scenarios: Seconds-first expression produces sub-minute slots, Five-field expression defaults seconds to zero, Invalid schedule rejected.
- [x] 2.3 Implement generic window derivation (default previous-interval and declared span/end_offset) with validation; verify unit tests cover Requirement: Slot-derived task window, Scenarios: Default window uses previous slot interval, Declared span and offset derive lookback window, Invalid window rule rejected.
- [x] 2.4 Document `triggers` configuration, seconds-first schedule syntax, window rule, policies, args/env, and a watcher-style example in `docs/docs/06-stations.md`; verify docs tests and check the documented YAML validates against the loader.

## 3. Task provenance, idempotency, and API representation

- [x] 3.1 Extend task persistence, `tasks.SubmitInput`, canonical routing content, and task wire representations with trigger provenance while preserving non-triggered behavior; verify tests cover Requirement: Trigger slot idempotency and provenance, Scenarios: Different triggers may share a slot timestamp and Trigger provenance is persisted on the task, and Requirement: Trigger provenance in task and config views, Scenarios: Triggered task exposes provenance and Manual task has no trigger provenance.
- [x] 3.2 Make scheduled task creation insert the task, provenance, slot ledger outcome, and watermark advance atomically, with duplicate-slot no-op and independent slot uniqueness despite default force; verify tasks/store tests cover Requirement: Trigger slot idempotency and provenance, Scenarios: Restart does not duplicate a slot task and Force does not bypass slot idempotency, and Requirement: Trigger scheduler state persistence, Scenario: Created slot and task commit together.
- [x] 3.3 Verify deleting a task created by a trigger does not re-fire its slot after a scheduler pass or restart; add a store/scheduler test covering Requirement: Trigger scheduler state persistence, Scenario: Deleted task does not re-fire its slot.

## 4. Scheduler loop and policies

- [x] 4.1 Implement `internal/triggers.Service` with injected clock, due-slot evaluation, watermark initialization/advance, task creation for active stations including stations with no inputs, pause/retirement suppression, and per-trigger error isolation; verify service tests cover Requirement: Daemon schedule trigger loop, Scenarios: Due slot creates ordinary task, Station without inputs can be triggered, Paused station suppresses triggered tasks, Trigger failure does not stop other work.
- [x] 4.2 Implement concurrency policy (`skip` default, `allow`) with active-task detection and persisted skipped-overlap outcomes; verify tests cover Requirement: Trigger concurrency policy, Scenarios: Overlapping slot is skipped, Overlap allowed creates concurrent tasks, Next slot runs after terminal completion, and Requirement: Trigger scheduler state persistence, Scenario: Overlap-skipped slot is recorded.
- [x] 4.3 Implement missed-slot handling (`skip` default, `once`) and first-observation initialization; verify tests with a controllable clock cover Requirement: Missed slot policy, Scenarios: Fresh trigger does not backfill history, Missed skip waits for next slot, Missed once creates only the latest missed slot.
- [x] 4.4 Wire the scheduler goroutine into `cmd/veriprocd/main.go` with the shared cancellation context and logger, and verify a daemon wiring/startup test observes scheduled task creation and clean shutdown.
- [x] 4.5 Document the scheduler loop and trigger package in `docs/docs/02-architecture.md` and `docs/docs/06-stations.md`; verify docs tests pass.

## 5. Run execution parameters and runtime provenance

- [x] 5.1 During run preparation, resolve trigger `args` (appended after station execution args) and trigger `env` (merged over execution env) from the frozen station revision, freeze them in the execution context, and include trigger parameters conditionally in the processing fingerprint while leaving non-triggered fingerprints unchanged; verify `internal/runs` tests cover Requirement: Trigger execution arguments and environment, Scenarios: Trigger args follow station args, Trigger environment overrides execution environment, Trigger values participate in processing fingerprint.
- [x] 5.2 Inject `VERIPROC_TRIGGER_ID` and `VERIPROC_TRIGGER_SLOT` for triggered runs and omit them for non-triggered runs, with runtime contract precedence over user env; verify executor/runs tests cover Requirement: Trigger runtime provenance variables, Scenario: Runtime provenance variables distinguish triggered runs.
- [x] 5.3 Verify trigger-supplied `args` with metacharacters are passed as literal arguments without shell parsing; add a runs/executor test covering the no-shell-interpretation guarantee.

## 6. Integration verification

- [x] 6.1 Add an end-to-end integration test using a seconds-resolution schedule on a no-input/no-output local station that writes `task-out.yaml`, proving scheduled task creation, run execution, downstream routing, force duplicate-fingerprint bypass, and restart idempotency with no CLI involvement; verify the test passes.
- [x] 6.2 Run targeted package tests plus the full Go test suite (`go test ./...`), `openspec validate --strict`, and documentation tests; fix any regressions and confirm no existing non-triggered behavior changes.

## Workflow follow-up

- Archive the change after review and implementation are complete.
