# Tasks

## 1. Configuration schema and validation

- [x] 1.1 Add `retention.working_roots.overrides` config types with optional positive `period` and optional non-negative `keep_last`, plus validation for non-empty unique `station_id`, at least one populated field, and requiring an enabled central working-root policy; verify config tests cover Requirement: Working-root retention overrides, Scenarios: Valid per-station overrides parsed, Blank or duplicate station_id rejected, Invalid override period rejected, Invalid override keep_last rejected, Empty override rejected, and Overrides require enabled central working_roots.
- [x] 1.2 Document the override schema, validation rules, effective-period precedence, and no-top-level-floor semantics in `docs/docs/05-configuration.md` and `docs/docs/11-operations.md`; verify `go test ./docs/...` passes and documented YAML validates against config loading.

## 2. Selection, period/floor behavior, and reporting

- [x] 2.1 Add bounded store task selection for a station with `keep_last` (newest eligible terminal tasks ordered by `created_at DESC, task_id DESC`, excluding protected IDs from expired candidates while preserving activity skips); verify store tests cover deterministic ordering, unexpired task floor consumption, and active-task slot exclusion.
- [x] 2.2 Extend effective working-root period resolution with central override precedence over station.yaml period then central period, and integrate per-station period/floor selection into sweeps with identical dry-run and real selection, station-filter scoping, station opt-out precedence, unchanged central-period orphan sweeping, effective-period station reporting, `skipped` report items with reason `keep_last`, station summary skipped counts, and structured stdout skip logging; verify retention service tests cover Requirement: Working-root period override, Scenarios: Override period applies to task cutoff, Period falls back through station then central config, Central override period takes precedence over station period, Station opt-out still wins over central override, Orphan sweep uses central period only, and Station report shows effective period; Requirement: Working-root keep_last floor, Scenarios: Old expired tasks beyond floor removed, Unexpired tasks consume floor slots, keep_last zero or absent disables floor, Active tasks do not consume floor slots, Stations apply independent floors, Period and keep_last combine per station, and Orphan sweep is unaffected by station floors; and Requirement: Working-root keep_last reporting, Scenarios: Protected expired task reported as skipped and Dry-run and real sweep agree on floor selection.
- [x] 2.3 Verify the existing skipped-report and station-period contract in CLI and HTTP API, add tests for a `keep_last` skipped task rendered by `veriproc retention run` and returned by the retention endpoint (including effective period), and update `docs/docs/08-cli.md`, `docs/docs/09-rest-api.md`, and `docs/docs/11-operations.md`; verify CLI/HTTP tests cover Requirement: Working-root keep_last reporting, Scenario: CLI shows keep_last skipped tasks, and `go test ./docs/...` passes.
- [x] 2.4 Update `sandbox/retention-example` to demonstrate central period/keep_last overrides, station opt-out precedence, central-period orphan sweeping, archive overrides, and skipped `keep_last` reporting; live-test dry-run, station filter, real sweep, cleanup worker, and `retention.log` against the sandbox instance and keep the demo configuration/README.

## 3. Integration verification

- [x] 3.1 Run `go test ./... -count=1`, `openspec validate --strict add-working-root-keep-last`, and docs tests; fix regressions and confirm configurations without overrides retain existing activity-skip, orphan, archive, and cleanup behavior.

## Workflow follow-up

- Archive the change after review and implementation are complete.
