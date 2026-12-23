# Tasks

## 1. Configuration and validation

- [x] 1.1 Add shared duration parsing with day suffix (`14d`) plus Go and ISO-8601 `PT` durations, and unit tests covering Requirement: Retention duration validation, Scenarios: Invalid period rejected and Day-suffixed period accepted.
- [x] 1.2 Add instance `retention` config types (including `scheduler_enabled`), optional `rolling_archives.<id>.retention` structured mapping with legacy scalar label compatibility, and `storage.log_dir`; verify config tests cover Requirement: Retention policy activation, Scenarios: Absent policy keeps all data, Legacy scalar archive label is a no-op, Active policy requires central schedule, Disabled working-root scope keeps data, and Scheduler deactivation keeps manual retention available; Requirement: Rolling archive retention policy, Scenario: Read-only archive policy rejected; and Requirement: Retention audit logging, Scenario: Log directory inside retention target rejected.
- [x] 1.3 Add station `retention` override fields to station loading/hash/config-view validation; verify loader tests cover Requirement: Per-station retention override (station override validation/config view) and `retention.enabled: false` opt-out fields, plus docs example validation in `docs/`.
- [x] 1.4 Document configuration keys and validation rules in `docs/docs/05-configuration.md` and station overrides in `docs/docs/06-stations.md`; verify `go test ./docs/...` passes and documented YAML validates against config/station loaders.

## 2. Persistence and cleanup worker boundary

- [x] 2.1 Add migration `0008_retention_cleanup.sql` with `cleanup_intents` and `cleanup_attempts` tables, indexes, and constraints; verify fresh and pre-change migration tests cover additive migration compatibility and cleanup intent persistence.
- [x] 2.2 Implement cleanup intent/attempt store repository with pending claim, claim-token/stale-claim recovery, idempotent result submission, retry state, and transactional task/run purge + intent insertion; verify store tests cover Requirement: Durable cleanup worker boundary, Scenarios: Purge and cleanup intent commit together and Restart recovers stale claim.
- [x] 2.3 Add transport-neutral `internal/cleanup` assignment/result/work-source/result-sink types and local worker loop with root containment, missing-target success, symlink escape rejection, and result persistence; verify worker tests cover Requirement: Durable cleanup worker boundary, Scenarios: Worker removes intent target and records result, Missing target retry succeeds idempotently, and Escaping path rejected.
- [x] 2.4 Update `docs/docs/14-data-model-reference.md` with cleanup intent/attempt tables and verify `go test ./docs/...` passes.

## 3. Working-root retention and orphan sweeping

- [x] 3.1 Add terminal-state/active-run-aware task selection queries and retention purge orchestration using non-cascade task purge plus cleanup intent creation; verify service/store tests cover Requirement: Working-root task retention, Scenarios: Old terminal task removed with runs and root, Active task skipped, and Unexpired child preserved.
- [x] 3.2 Implement per-station effective-period resolution (central default, station override, station opt-out) and skipped-task reporting; verify service tests cover Requirement: Per-station retention override, Scenarios: Station period override applies, Station opt-out keeps tasks, and Default station uses central period.
- [x] 3.3 Implement orphan working-root scanning and unreferenced old-directory intent creation under `working_root_base`; verify tests cover Requirement: Working-root task retention, Scenarios: Orphan working root removed and Watcher state preserved.
- [x] 3.4 Implement retention scheduler loop with UTC cron scheduling, optional activation via `scheduler_enabled`, scope/item error isolation, no-op empty scopes, and no synthetic task/run creation; verify service/daemon tests cover Requirement: Retention policy activation, Scenario: Scheduler deactivation keeps manual retention available; and Requirement: Retention scheduler loop, Scenarios: Scheduled sweep executes enabled scopes, No synthetic retention task created, Scope failure is isolated, and Sweep with no enabled scope is a no-op.

## 4. Rolling archive retention

- [x] 4.1 Implement rolling archive policy resolution and top-level entry scanner (mtime basis, missing-root error isolation) with opt-in/unconfigured/disabled/read-only protections; verify service/scanner tests cover Requirement: Rolling archive retention policy, Scenarios: Explicit archive policy enables cleanup, Unconfigured archive is untouched, and Disabled archive policy keeps entries; and Requirement: Rolling archive retention execution, Scenarios: Old top-level entry removed, Young entry kept and nested old file not independently removed, and Missing archive error is isolated.
- [x] 4.2 Create archive-entry cleanup intents and worker execution without touching artifact/publication metadata; verify integration tests cover Requirement: Rolling archive retention execution, Scenario: Artifact metadata preserved, and path containment/worker safety for archive entries.
- [x] 4.3 Document rolling archive retention configuration, safety rules, and metadata-preservation behavior in `docs/docs/05-configuration.md` and `docs/docs/11-operations.md`; verify docs tests pass.

## 5. Retention audit logging

- [x] 5.1 Implement central `retention.log` writer under `storage.log_dir` with station/archive identifiers, sweep summaries, best-effort log failure handling, and structured daemon stdout summaries/errors; verify tests cover Requirement: Retention audit logging, Scenarios: retention.log records station and archive deletions, No log directory uses stdout only, and Log write failure does not reverse cleanup.
- [x] 5.2 Wire retention scheduler and cleanup worker into `cmd/veriprocd/main.go` with shared shutdown context; verify daemon wiring tests cover startup/shutdown and no synthetic task/run, and update `docs/docs/02-architecture.md` and `docs/docs/11-operations.md` with retention loop/logging docs and passing docs tests.

## 6. On-demand retention API and CLI

- [x] 6.1 Add retention service `RunNow` options for `dry_run` and `station_id` with side-effect-free dry-run reporting, station-only working-root filtering, and unknown-station no-op; verify service tests cover Requirement: On-demand retention sweep, Scenarios: On-demand sweep executes configured policies, Dry-run reports planned cleanup without mutation, Station filter restricts sweep to station, Unknown station filter is a no-op, and On-demand sweep works with scheduler deactivated.
- [x] 6.2 Add operator-authorized `POST /api/v1/maintenance/retention` handler with request validation (`dry_run`, `station_id`, unknown-field rejection) and structured report response; verify HTTP API tests cover Requirement: Maintenance retention endpoint, Scenarios: On-demand retention endpoint returns report, Retention endpoint rejects unknown fields, and Retention endpoint requires operator authorization.
- [x] 6.3 Add `veriproc retention run [--dry-run] [--station ID] [--force]` command with preview/confirmation, output modes, and exit-code handling; verify CLI tests cover Requirement: Retention Run Command, Scenarios: Dry-run retention command reports projected work, Station filter passed to API, Confirmation prompt and force, and Retention command surfaces API validation error.
- [x] 6.4 Document `veriproc retention run` in `docs/docs/08-cli.md`, `POST /api/v1/maintenance/retention` in `docs/docs/09-rest-api.md`, and on-demand usage in `docs/docs/11-operations.md`; verify docs tests pass and documented command/endpoint inventory matches implementation.

## 7. Integration verification

- [x] 7.1 Add an end-to-end test spanning config, migration, retention sweep, cleanup intents, working-root/orphan deletion, rolling archive entry deletion, retention.log/stdout output, and on-demand dry-run/station-filter behavior; verify the test passes and all requirement scenarios above are exercised.
- [x] 7.2 Run the full Go test suite (`go test ./...`), `openspec validate --strict add-scoped-retention`, and docs tests; fix regressions and confirm no existing retention-disabled or cleaner behavior changes.

## 8. Rolling archive retention overrides and keep_last

- [x] 8.1 Add per-archive top-level `keep_last` and ordered glob `overrides` (`glob`, optional `period`, `keep_last`) to `rolling_archives.<id>.retention` config parsing and validation; verify config tests cover Requirement: Rolling archive retention overrides and keep_last, Scenario: Invalid override rejected.
- [x] 8.2 Apply first-match glob overrides and the `keep_last` floor in rolling archive sweeps with per-rule newest-by-mtime protection and top-level fallback; verify service tests cover Scenarios: Glob override applies period deviation, Glob override keep_last keeps newest matched, Unmatched entries use top-level policy, and keep_last zero disables floor.
- [x] 8.3 Surface kept-by-`keep_last` entries in retention report and CLI with reason; verify service and CLI tests cover Scenario: Kept entries reported.
- [x] 8.4 Document `keep_last` and glob overrides in `docs/docs/05-configuration.md` and `docs/docs/11-operations.md`; verify `go test ./docs/...` passes.

## 9. Retention infrastructure preflight

- [x] 9.1 Add audit-log preflight validation and abort non-dry-run sweeps before any DB/FS/intent/audit mutation on failure while keeping dry-run side-effect free; verify service/audit tests cover Requirement: Retention infrastructure preflight, Scenarios: Preflight failure aborts before cleanup, Dry-run skips writable log preflight, and Post-preflight log failure does not reverse cleanup.
- [x] 9.2 Map preflight failures to HTTP 503 `dependency_unavailable` and CLI unavailable exit behavior; verify HTTP/CLI tests cover the endpoint and command preflight failure scenarios.
- [x] 9.3 Document preflight behavior in configuration, REST API, CLI, architecture, and operations docs; verify `go test ./docs/...` passes.

## Workflow follow-up

- Archive the change after review and implementation are complete.
- After deployment, enable ADPP retention with a dry-run/report-only period check before enabling destructive sweeps.
