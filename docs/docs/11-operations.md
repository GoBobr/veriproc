# 11. Operations

This page covers day-to-day operation of a running instance: rolling archives and input
selection, publication, retries, split groups, cleaning, and recovery.

## 11.1 Rolling archives & input selection

Rolling archives are named read-write directories declared in
[`rolling_archives`](05-configuration.md) and grouped into ordered
[`product_categories`](05-configuration.md). When a run is prepared, each station input is
resolved by:

1. taking the input's `category` and scanning that category's folders **in order**;
2. parsing candidate filenames with the classical `naming.filenames.filename_pattern`;
3. selecting objects by the input's `window_match` rule against the (margin-adjusted)
   processing window;
4. applying any `filter` rules declared on the input (e.g. `filename_component`, which
   keeps only candidates whose parsed component value matches the corresponding component
   of an already-resolved earlier input);
5. grouping survivors by logical interval and picking one winner per group.

Earlier folders win, so place authoritative archives ahead of fallbacks. The selected set
is frozen into the run's **manifest** and symlinked under the working root's `input/`.

Folder scanning is name-first: entries whose names fail the input's effective
`filename_pattern` (or glob) are excluded **without any filesystem inspection**, so an
unrelated broken symlink or unreadable file in a shared archive cannot fail a run for
other stations. Winner selection itself depends only on filename metadata and folder
priority; after a winner is picked, its readability is validated: if the *selected*
candidate cannot be read (dangling symlink, permissions), preparation fails with a fatal
error naming the offending path and file type — repair or remove that file and resubmit
the task. Unreadable non-winning candidates are ignored and never staged, so a
concurrently-populated archive does not block runs whose winner resolves elsewhere.

**Tip:** if a mandatory input does not resolve, the run fails early in `preparing`. Check
that the file type, category folders, and filename pattern actually match the files on
disk. If the input declares a `filter`, also verify that the referenced `source_file_type`
is already resolved (appears earlier in the `inputs` list) and that its winner's component
value matches at least one candidate.

## 11.2 Output validation & publication

After a job finishes, finalize validates the declared `outputs[]` in the working root. An
output marked with `publish` is queued for **publication** to its target rolling archive.

The **publisher** loop:

- claims durable pending publication records independently of the dispatcher; worker
  concurrency is bounded by `publisher.workers` (default 1);
- resolves each record's configured archive ID to its own archive root and applies the
  station's `publish.mode` (`copy`/`move`/`symlink`/`hardlink` — see
  [Stations & Job Orders §6.5](06-stations.md#publication-modes));
- records attempts, metadata-only verification outcomes, target identity, and any
  downstream-overwrite guard references.

Publication is **asynchronous at the execution layer but a completion gate**: finalization
persists intents and returns. The run stays `finalizing` (with `finalization_stage=publication`)
until all required publications are terminal, then routing creates downstream tasks exactly
once. A failed or `unverified` target transitions the run **and task** to `failed` with
`failure_stage=publication`, retaining `finalization_stage=publication` and a failure reason;
they no longer appear as active work. Only an audited same-run republish can reopen this
recoverable failure. Client requests and dispatcher polls for other work continue normally.

Use `veriproc run republish TASK_ID/rN` (or `POST /api/v1/runs/{run_id}/republish`) after
correcting the target/archive. For a publication-failed run, acceptance changes that same
run to `finalizing/publication` and its task to `running` when no other required publication
remains failed; no new run, retry index, or scheduler job is created. The call only enqueues
work and returns `202 Accepted`; it never copies bytes inline. Select individual publications
with `--publication`, override the policy with `--on-existing verify|overwrite|skip`, and
supply `--force --reason "…"` for an audited overwrite of a target already consumed as a
downstream input.

Inspect publication outcomes in the run's `logs/publication.log` (also exposed
by `veriproc logs TASK_ID/rN` as a `PUBLICATION_LOG` artifact). It is written by
the control plane, not the station process, with one key/value line per terminal
attempt:

```text
2026-12-12T20:36:22Z run=run-... task=ghgrem-... retry=0 publication=pub-... attempt=1 \
  output="product.nc" archive=rolling-orbit target_dir="/archive/..." \
  target="/archive/.../product.nc" mode=hardlink on_existing=verify \
  state=published verification=verified
```

All published outputs are listed individually. Failed attempts include
`failure_stage` and `failure_reason`; retry attempts are appended so the
history shows what changed. Duplicate result delivery does not duplicate a
line. `run_out.log` and `run_err.log` remain processor-only and do not receive
publication events. A failure to write this auxiliary log is reported in the
daemon log but does not reverse the durable publication outcome; the API
publication records remain authoritative.

## 11.3 Retries

A retry creates a new run for an existing task with the next retry index (`r1`, `r2`, …):

```bash
curl -X POST http://localhost:8080/api/v1/tasks/{task_id}/retry
```

The new run re-resolves inputs and re-renders the job order. Because the **processing
fingerprint** is computed from the output-affecting context, a retry that resolves the same
inputs and revision is a `duplicate`; a retry after inputs/revision changed is a new
`canonical` candidate. This is what makes retries safe.

## 11.4 Split groups (fan-out / fan-in)

Use split groups when a wide window is divided into sub-windows processed independently and
then aggregated.

- Associate fan-out tasks with a group via `--split-group <id>` on `submit` (or the API
  `split_group_id`).
- The group state is **derived** from members: `open`/`aggregating` while any member is
  active; `complete` when all members are terminal and at least one is canonical; `failed`
  when a member fails and none is canonical.
- Inspect and finalize:

```bash
veriproc group list
veriproc group get <split_group_id>
veriproc group close <split_group_id>   # finalize fan-in
```

Members carry a role: `contributing` (fan-out) or `aggregation` (fan-in). Closing a group
coordinates completion so aggregation can proceed deterministically.

## 11.5 Cleaning & deletion

Three levels of deletion are available:

| Scope | CLI | API |
|-------|-----|-----|
| One run | `veriproc run delete <run_ref>` | `DELETE /api/v1/runs/{run_id}` |
| One task (all runs) | `veriproc task delete <task_id>` | `DELETE /api/v1/tasks/{task_id}` |
| Bulk by cutoff | `veriproc clean --before … --by … [--station …]` | `POST /api/v1/maintenance/clean` |

Behavior:

- **Dry-run first.** `--dry-run` returns a report (`TasksDeleted`, `RunsDeleted`,
  `ArtifactsDeleted`, `WorkingRootsRemoved`, `Errors`) without deleting.
- Deletion removes database rows **and** the associated working roots on disk.
- Canonical runs are protected by the cleaning rules; bulk clean targets non-canonical and
  terminal state by default. Prefer cleaning by `processing-window` to retire old sensing
  windows, or `processing-time` to retire by when work was created.

```bash
veriproc clean --before 2025-07-01T00:00:00Z --by processing-window --dry-run
veriproc clean --before 2025-07-01T00:00:00Z --by processing-window --force
```

### 11.5.1 Scoped retention

Scoped retention is opt-in per central working-root policy, per station override, and
per rolling archive (see [Configuration §5.13](05-configuration.md#513-rolling_archives--named-archive-roots)).
The daemon runs it on `retention.schedule` without creating a synthetic task or run,
and operators can trigger one sweep on demand:

```bash
veriproc retention run --dry-run                    # preview all enabled scopes
veriproc retention run --dry-run --station SCENE-L2 # one station's working roots only
veriproc retention run --force                      # execute after preview, no prompt
```

Rolling archive cleanup is opt-in per archive and uses top-level entry mtime; old
nested files inside a young top-level directory are not independently removed.
Filename-glob `overrides` can deviate the period and `keep_last` floor per rule so
long-cadence products (for example an annual `SRFMAP_AX`) always retain their newest
entries; matched entries are shown in the report under `archive_kept`. Rolling cleanup
removes filesystem bytes only — artifact and publication metadata rows stay intact. Working-root retention selects terminal tasks older than the effective
station period (central `working_roots.overrides[station_id].period`, then station
`retention.period`, then central `working_roots.period`), skips active tasks, purges
selected tasks/runs non-cascading so unexpired descendants survive (nullable references
are cleared), and sweeps only unreferenced old directories directly under
`working_root_base`. Station `retention.enabled: false` still opts the station out;
orphan-root sweeping always uses the central working-root period. Optional per-station
`working_roots.overrides[station_id].keep_last` retains the newest `N` eligible terminal
tasks even when expired (unexpired eligible tasks count toward the floor; active tasks do
not); protected expired tasks are listed under `skipped` with reason `keep_last` and are
not queued or audit-logged as deletions. Station summaries in the report carry the
resolved effective period. Watcher state outside `working_root_base` is never touched.

Deletion uses durable cleanup intents/attempts processed by the daemon cleanup worker;
inspect the report's `cleanup_intents` and the audit log. If `storage.log_dir` is set,
`retention.log` records per-item station/task/run or archive/path outcomes (working-root
lines include `station_id`, `task_id`, `run_id`; archive lines include `archive_id` and
relative path) plus sweep summaries. Without `log_dir`, summaries go to daemon stdout
only. Before any non-dry-run sweep mutates state the daemon verifies `log_dir` and
`retention.log` are writable; if not, the sweep aborts with an infrastructure-preflight
error (HTTP 503 `dependency_unavailable`, CLI exit 7) and no rows, files, intents, or log
lines change. Ensure `storage.log_dir` is writable by the daemon (or container) UID/GID,
for example group-writable `data/logs` in container deployments. Dry-run skips this
writable preflight. A log write failure after preflight succeeds is reported but never
reverses or delays cleanup state.

Staged rollout (recommended): configure policies with `scheduler_enabled: false`, run
`veriproc retention run --dry-run` and review the report, then run manually with
`--force`, and only enable the automatic schedule after verification.

## 11.6 Recovery & reconciliation

VeriProc is designed to survive daemon restarts without duplicating canonical work:

- Control state is durable in SQLite; the run state machine uses conditional transitions so
  a step is never skipped or repeated.
- On restart, in-flight runs are reconciled against executor state and filesystem markers.

The **reconciler** loop handles **stale runs** — runs in `running` with no poll progress
past a threshold. It reads the exit-code marker written by the executor/wrapper, and if the
job has actually finished, moves the run into `finalizing` so it can complete. This recovers
from lost scheduler tracking (e.g. an executor restart) without manual intervention.

The reconciler's stale-detection query only aggregates job observations for runs that are
currently in `dispatched`/`running`, so its cost stays proportional to the number of active
runs rather than the total number of jobs accumulated over the instance's lifetime.

## 11.7 Station pause/unpause

Pausing a station stops admission of new work and dispatch of prepared runs for
it without affecting in-flight execution:

```bash
veriproc station pause <station_id>
veriproc station unpause <station_id>
```

Accepted tasks with no run remain accepted and visible as queued work; they are
not input-resolved while held, so a temporary input gap cannot fail them during
the pause. Already prepared `ready` runs remain undispatched, and dispatched or
running jobs continue through polling and finalization. Unpausing releases both
held tasks and ready runs automatically. Preparation that was already in flight
when pause was requested is not rolled back, but any resulting ready run remains
subject to the dispatch barrier.

Use this to drain or hold a station during maintenance.

## 11.8 Health & readiness

- `GET /health` → `{"status": "up" | "shutting_down"}` — process liveness.
- `GET /readiness` → `{"status": "ready" | "not_ready", "dependencies": [...]}` — all
  registered dependency checks pass.

Wire `/health` to a liveness probe and `/readiness` to a readiness probe. On shutdown the
daemon flips readiness to `not_ready` first, so load balancers drain it before it exits.

## 11.9 Observability

- Structured logs (zerolog) in `json` (machine ingest) or `console` (human) format.
- Each request carries a correlation ID (`X-Correlation-ID`) threaded through logs.
- Run/job records, manifests, artifacts, and provenance links provide an audit trail; the
  working root holds the durable job order, inputs, outputs, and logs for any run.
  `logs/publication.log` is the control-plane-owned publication audit; `run_out.log`
  and `run_err.log` remain the station process's stdout/stderr.
- Central retention summaries/errors are structured daemon logs; when
  `storage.log_dir` is configured, item and sweep outcomes are appended to
  `retention.log` in that directory.
