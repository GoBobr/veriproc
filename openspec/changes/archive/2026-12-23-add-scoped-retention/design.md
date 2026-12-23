# Design

## Context

See `proposal.md` for motivation and `specs/retention/spec.md` for the behavior
contract. Current implementation facts that shape the design:

- `internal/cleaner` removes DB rows transactionally and then calls
  `os.RemoveAll` directly in the daemon; `internal/publisher`/`internal/publication`
  already demonstrate a durable, transport-neutral assignment/result worker
  boundary.
- Daemon logging writes only to stdout via `internal/logging`; only per-run
  working roots have a `logs/` directory (`run_out.log`, `run_err.log`,
  `publication.log`).
- `rolling_archives.<id>.retention` is currently an unused scalar label
  (`keep-fixtures`), while `RollingArchive.Mode` already distinguishes
  `read_only` and `read_write`.
- Station trigger schedules use a seconds-first UTC cron parser in
  `internal/triggers`; duration parsing currently accepts Go and ISO-8601 `PT`
  durations but not day suffixes.
- The cleaner's cleanup selection currently filters only by timestamp/
  station, not run/task state. Retention must not inherit that gap.

## Goals / Non-Goals

**Goals:**

- Add a daemon-owned retention scheduler driven by the central schedule and scope
  policy.
- Keep deletion opt-in by default and respect per-station and per-archive
  overrides without deleting unexpired descendants.
- Isolate all filesystem deletion behind durable cleanup intents/attempts and a
  worker boundary modeled after publication.
- Write a central append-only retention audit trail without requiring a station
  task or run.

**Non-Goals:**

- No console or executor changes in this change. Existing operator `clean`
  commands continue to use the existing cleaner behavior.
- No external cleanup agent implementation; only the local worker and the
  transport-neutral boundary are delivered now.
- No general rolling-archive policy or default period.
- No archive aging by filename timestamp (mtime only in this change; filename
  basis can be added later without changing the config shape).
- No automatic deletion of rolling-archive artifact/publication metadata rows.

## Decisions

### Config model and validation

Add `Retention *RetentionConfig` to `config.Config` (presence enables the
feature), with:

- `scheduler_enabled` (optional bool, default true): `false` keeps policy
  configuration available to manual CLI/API sweeps while preventing the daemon
  from starting the autonomous schedule loop.
- `schedule` using the same seconds-first UTC cron grammar as station triggers;
  required whenever scheduler is enabled and any effective policy exists;
  validated if present even when `scheduler_enabled: false`.
- `sweep_orphan_roots` (default true when working-root scope enabled).
- `working_roots` (`enabled *bool`, `period`, default `enabled=true` when block
  present, `basis` default/fixed `processing-time`). Central working-root scope
  is the master switch; station overrides refine it.
- `sweep_orphan_roots` (default true when working-root scope enabled).

Add `LogDir` to `config.PathsConfig` (`storage.log_dir`). Validate it is not
inside `working_root_base` or an opted-in archive root.

Rolling-archive config gets a structured `retention` value supporting both
legacy scalar strings and a mapping. Implement a custom `UnmarshalYAML` type:

- scalar string -> legacy label, no policy (keeps `keep-fixtures` compatible);
- mapping -> `{enabled *bool, period, basis, keep_last, overrides}` with `basis`
  accepted only as `mtime` in this change; active policy requires positive
  `period`;
- `keep_last` (optional non-negative int, default 0) is the number of newest
  entries per rule that are retained even when expired; `0` disables the floor;
- `overrides` is an ordered list of `{glob, period, keep_last}` entries matched
  against the top-level entry filename with `path.Match`; first match wins,
  omitted fields fall back to the top-level policy, invalid globs/periods or
  negative counts fail validation;
- active mapping on `mode: read_only` is rejected at validation.

Station config adds optional `Retention *StationRetention` (`enabled *bool`,
`period`) to `stations.Definition`. It is normalized, included in station
content hash/revision/config view, and validated locally; daemon startup
cross-validates that a central schedule exists and that central working-root
retention is enabled if any station override is present (reject misconfigured
overrides instead of silently ignoring them).

Introduce a small shared duration parser supporting Go durations, ISO-8601 `PT`
durations, and day suffix (`14d`) used by retention config (and reusable by
trigger window parsing). The cron parser is reused from `internal/triggers`
(`ParseSchedule`/`Next` semantics) or extracted into a small shared package if
needed; avoid duplicating cron grammar.

### Scheduling

Create `internal/retention.Service` with injected store, registry/config,
cleanup work source/sink, scanner, clock, logger, and schedule. `Run(ctx)`
waits for the next central cron slot in UTC and performs one sweep only when
`scheduler_enabled` is true; there is no backfill at startup (missed slots wait
for the next slot). When `scheduler_enabled: false`, the daemon wiring skips
starting `Run` while on-demand sweep methods remain available. Sweeps are
idempotent and do not create tasks/runs. Each scope and item is error-isolated
with `errors.Join`/logging so one failure does not abort the sweep.

### Working-root selection and deletion

- Terminal task definition: task state in `completed`, `failed`, `cancelled`
  and no run in a non-terminal state. Expired active/stuck tasks are skipped
  and logged.
- Effective period: destination station's `retention.period` if present and
  station enabled, else central working-root period; station `enabled: false`
  or central scope disabled skips it.
- Age basis: `tasks.created_at <= now - effective_period` (processing time).
- Select expired tasks by station using a new terminal-aware store query; purge
  each station's selected task IDs with the existing **non-cascade** purge
  helpers (`PurgeTasks(..., cascade=false)`) so descendants keep their own
  retention clock and nullable references are nullified. Working roots of the
  purged tasks come from `PurgeResult` and are converted into cleanup intents in
  the same DB transaction as the purge.
- Orphan sweep: a scanner adapter enumerates top-level directories under
  `working_root_base`; retention excludes paths still referenced by any live
  run row, then creates cleanup intents for entries older than the central
  working-root cutoff. It never descends into or touches `data/state/watcher` or
  any path outside `working_root_base`.

### Rolling archive retention

- For each archive with an active mapping policy and `mode: read_write`,
  scanner enumerates only top-level entries (files/directories/symlinks) with
  name, kind, size, mtime. Missing/unreadable root produces a scope error and
  continues with other archives.
- Resolve each entry's effective rule by matching its name against the ordered
  `overrides` globs (first match wins), falling back to the top-level policy.
  An entry is expired when `mtime <= now - effective_period`.
- Within each rule's matched set, sort entries by mtime descending and protect
  the newest `keep_last` entries from deletion even when expired, recording them
  in the report with a `keep_last` reason.
- Select remaining expired entries; create cleanup intent keyed by archive ID +
  relative entry path; worker removes entry recursively only when under the
  configured archive root.
- Rolling cleanup deletes filesystem entries only; artifact/publication rows are
  untouched. The control-plane audit records archive ID/path/result in cleanup
  intent attempts and `retention.log`.

### Durable cleanup intents and worker boundary

New package `internal/cleanup` (transport-neutral, no store/HTTP dependency)
defines `Assignment`, `Result`, `WorkSource`, `ResultSink` and a local worker
loop analogous to `publication`/`publisher`:

- Assignment kinds: `working_root`, `orphan_root`, `archive_entry`; carries
  intent ID, claim token, owner identifiers (`station_id`/`archive_id`,
  `task_id`/`run_id`), and relative/root identifier. Worker resolves allowed
  root paths locally and rejects escaping paths/symlinks leaving the root.
- Local remover uses a guarded `os.RemoveAll` only in the worker adapter;
  missing target is success. Retention policy code never calls filesystem
  removal.
- Store migration `0008_retention_cleanup.sql` adds:
  - `cleanup_intents` (ID, kind, station/archive/task/run refs, root/path,
    state, attempts, claim token/expiry, timestamps, unique key for active
    intent/path);
  - `cleanup_attempts` (attempt ID, intent ID, attempt number, claim token,
    state, failure stage/reason, result metadata, timestamps).
- Store repository supports pending claim, stale-claim recovery on startup,
  result submission (idempotent/duplicate-safe), retry with backoff, and
  transactional insertion alongside task/run purge. Recovery marks interrupted
  claimed attempts retryable, as publication recovery does.
- Existing `internal/cleaner` manual commands remain unchanged initially; only
  retention uses the intent boundary.

### On-demand API and CLI trigger

Add an operator-only REST operation `POST /api/v1/maintenance/retention` that
runs one immediate retention sweep using the current daemon configuration. The
JSON request accepts optional `dry_run` and `station_id` fields and rejects
unknown fields; the response is the structured sweep report (planned/removed
tasks/runs/working roots/orphan roots/archive entries, skipped active items, and
errors). The endpoint requires operator authorization when API auth is enabled,
matching existing `maintenance/clean` operations.

`dry_run=true` MUST be strictly side-effect free: evaluate the same configured
selection/scanner logic and return projected work, but perform no DB purge, no
filesystem removal, no cleanup-intent creation, and no `retention.log` append.
`station_id` restricts the sweep to that station's working-root scope; rolling
archive scope and orphan-root sweep are skipped because they are not
station-scoped. An unknown station yields an empty no-op report, matching
`clean --station` behavior.

Add CLI command `veriproc retention run [--dry-run] [--station STATION_ID]
[--force]` as a thin API client (`cmd/veriproc`). `--dry-run` sends
`dry_run=true` and renders the report without a destructive call; `--station`
maps to `station_id`. Without `--dry-run`, the command performs a dry-run
preview and asks for confirmation unless `--force` is given, mirroring
`veriproc clean`; `--force` skips the prompt. Use existing global output-mode,
stderr, and exit-code conventions. Existing `veriproc clean` remains unchanged.

### Logging

- Add `internal/retention` audit writer appending to
  `<storage.log_dir>/retention.log` with a mutex, best-effort semantics like
  `publication.log`; store intent/attempt rows remain authoritative.
- Before any non-dry-run sweep mutation, run a retention infrastructure preflight
  that creates/opens `<storage.log_dir>/retention.log` for append; failure aborts
  before DB purge, cleanup-intent creation, filesystem cleanup, or audit writes.
  Dry-run skips writable log preflight to remain strictly side-effect free.
  Preflight failure maps to HTTP 503 `dependency_unavailable` and CLI unavailable
  exit code; append failures after a successful preflight remain non-reversing and
  are reported as sweep errors.
- Emit structured daemon stdout events for sweep start/end, per-scope/station/
  archive summaries, skips, errors, and recovered results. Detailed per-item
  deletion lines go to `retention.log`; worker logs go to worker stdout.
- Write one outcome line per deleted task/run root and archive entry with
  `scope`, `station_id` or `archive_id`, identifiers, path, age/size summary,
  and result. Do not recursively enumerate files inside a deleted working root.

## Risks / Trade-offs

- **[Risk] Cleanup targets can be large (terabytes), making a single sweep slow.**
  → Run cleanup intents asynchronously in a bounded worker loop; allow the
  scheduler sweep to enqueue work quickly and batch/retry removal over time.
- **[Risk] External worker path permissions/mount mismatch.** → Local worker is
  default; assignment carries symbolic root + relative path and worker resolves
  locally with containment checks; failures persist for retry/audit.
- **[Risk] Parent-child retention overrides leave nullified parent links.** →
  Accepted trade-off to honor per-station periods without deleting unexpired
  children; document that retention is per-task retention, not graph-atomic.
- **[Risk] Rolling mtime changes on republish/touch.** → Accepted first-version
  basis; future filename/product-window basis can be added by extending config
  enum without schema migration.
- **[Risk] Archive files deleted while operators expect replay.** → Explicit
  per-archive opt-in, dry-run/report logging, and documentation warning that
  rolling period must exceed replay/reprocessing needs.
- **[Risk] Active task deletion race.** → Selection uses terminal-state and
  active-run checks in the same transaction that purges/enqueues intents;
  skipped tasks are logged.
- **[Risk] Audit log directory/file permissions or disk issues.** → Preflight
  checks writability before any destructive sweep mutation and fails fast with an
  actionable error, while post-preflight append failures stay best-effort and
  never reverse durable cleanup results.

## Migration Plan

- Additive DB migration `0008_retention_cleanup.sql`; no existing tables change
  shape. Fresh and pre-change migration tests must pass.
- No config change is required for existing deployments: absent `retention`
  block means no retention; scalar archive labels still parse.
- Enable in ADPP explicitly after deployment by adding `storage.log_dir`,
  central working-root retention, and per-archive `adpp-ra` policy; run with
  dry-run/log-only validation first, then enable deletion. Rollback: set
  `enabled: false` or remove the retention block and clean up pending intents if
  needed.
