# Proposal

## Why

VeriProc currently provides destructive maintenance only through operator-driven
`veriproc clean` / REST calls, while deployments accumulate old task/run rows,
working-root directories, and rolling-archive products indefinitely. The ADPP
instance already holds terabytes of old working roots and `adpp-ra` archive
products that must expire automatically, but deletion should remain opt-in and
scoped: absence of a retention policy must keep all data, rolling archives must
be selected individually, and filesystem deletion in the daemon should not be
hard-wired to direct `os.RemoveAll` calls.

## What Changes

- Add an optional daemon-side retention scheduler configured under a new
  instance `retention:` block with a seconds-first UTC cron schedule, a
  `scheduler_enabled` switch for staged rollout, and a working-root scope
  (`period`, default age basis `processing-time`).
- Allow per-station `retention:` overrides in `station.yaml` (`period` and
  `enabled`), while keeping central scheduling.
- Add optional per-rolling-archive structured `retention:` policies under
  `rolling_archives.<id>`; there is no global rolling-archive default. Legacy
  scalar values such as `keep-fixtures` remain accepted as no-op policy labels.
- Allow per-archive rolling retention `overrides` matched by filename glob, each
  carrying an optional deviating `period` and a `keep_last` floor that always
  retains the newest N matched entries by mtime; unmatched entries use the
  archive's top-level policy.
- Delete only terminal tasks older than the effective period, skip active or
  stuck work, remove associated runs/rows/working roots without cross-station
  cascading into descendants that have their own retained period, and optionally
  sweep unreferenced working-root directories.
- Delete opted-in rolling-archive top-level entries older than the archive's
  period without deleting artifact/publication metadata records.
- Execute filesystem removal through a publication-like durable cleanup
  intent/assignment worker boundary, with local in-process execution first and
  a transport-neutral interface that can later be backed by an external worker.
- Add optional centralized daemon log directory `storage.log_dir` and write an
  append-only `retention.log` audit trail for working-root/station and rolling
  archive deletions, alongside structured daemon stdout summaries/errors. Verify
  log infrastructure is writable before any non-dry-run sweep mutation so a log
  failure cannot surface only after data has been deleted.
- Add an operator-only REST endpoint and CLI command for an immediate retention
  sweep: `POST /api/v1/maintenance/retention` and
  `veriproc retention run [--dry-run] [--station STATION_ID] [--force]`.
  `--dry-run` reports planned work without mutating DB/filesystem or enqueueing
  cleanup intents; `--station` restricts the sweep to that station's
  working-root scope.
- `scheduler_enabled: false` keeps configured policies usable by on-demand
  CLI/API sweeps while disabling the automatic daemon schedule loop, allowing
  staged rollout after manual testing.
- No policy configured means do nothing: no retention loop, no cleanup intents,
  and no log files. Existing operator `clean` commands remain available; the
  CLI/API additions are additive and do not change existing endpoints/commands.

## Capabilities

### New Capabilities

- `retention`: Opt-in daemon retention policies for working-root/task/run
  cleanup and per-rolling-archive cleanup, including scheduling, per-station
  overrides, cleanup-intent execution, orphan-root sweeping, on-demand sweep
  behavior, and audit logging.

### Modified Capabilities

- `api`: Add the operator-only `POST /api/v1/maintenance/retention` endpoint for
  an immediate on-demand retention sweep with dry-run and station filtering.
- `cli`: Add `veriproc retention run [--dry-run] [--station ID] [--force]` as a
  thin client over the retention maintenance endpoint.

## Impact

- **Configuration:** new optional instance `retention` and `storage.log_dir`
  keys; new structured `rolling_archives.<id>.retention` mapping with legacy
  scalar label compatibility; new optional station `retention` fields.
- **Persistence:** additive migration for durable cleanup intents/attempts and
  claim/retry state; existing task/run cascade deletion helpers reused.
- **Daemon:** new retention maintenance loop and cleanup worker wired into
  `cmd/veriprocd`; no synthetic retention task/run and no HTTP/token dependency.
- **REST API / CLI:** additive `POST /api/v1/maintenance/retention` endpoint and
  `veriproc retention run` CLI command with `--dry-run`, `--station`, and
  confirmation/`--force`; existing API/CLI behavior is unchanged.
- **Filesystem:** working roots, orphan roots under `working_root_base`, and
  opted-in `read_write` rolling archive top-level entries only; `read_only`
  archives and `data/state/watcher` markers are never touched.
- **Logging/docs:** central optional `retention.log`, daemon stdout summaries,
  and updates to configuration, station, operations, architecture, and data-model
  documentation.
- **Affected code:** `internal/config`, `internal/stations`, a new retention
  service plus cleanup worker/intent packages, `internal/store` migration/repo,
  `internal/httpapi`, `cmd/veriproc`, `cmd/veriprocd`, and tests. Console and
  executor adapters are unchanged.
