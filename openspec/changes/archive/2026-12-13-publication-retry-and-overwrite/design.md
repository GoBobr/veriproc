# Design

## Context

Current finalization (`internal/runs/finalize.go`) validates outputs, decides canonicality, calls `fileops.PublishObject` for every publish declaration, builds the downstream plan, and only then commits one transaction that inserts artifacts, publication records, downstream tasks, and `complete` state. `PublishObject` returns success when the destination exists, without comparing bytes. A publish error calls `MarkFailedAndLog`, so an executed run becomes terminal `failed` with no publication-specific recovery path.

The copy happens synchronously inside the dispatcher's finalization path. Large outputs therefore delay dispatch, polling, and other finalization work, even if they do not block every HTTP handler. The existing async `internal/publisher` repeats a simpler publication implementation and resolves every record against one archive base. The dispatcher periodically calls `Finalize` for every `finalizing` run, so any new blocking state must avoid reprocessing failed publications in a hot loop. Terminal-state immutability and run-scoped retry isolation rule out reviving a failed run as a new execution attempt. See proposal.md for motivation.

## Goals / Non-Goals

**Goals:**
- Make publication durable, independently inspectable, and retryable without another run or scheduler job.
- Remove publication byte movement from finalization and bound its concurrency independently of the dispatcher.
- Ensure an existing archive target is never accepted as success without a defined, cheap verification outcome.
- Preserve finalization's atomic downstream commit and exactly-once task/routing behavior.
- Keep publication worker execution independent of the store so it can later run as an API-only agent on a filesystem host.
- Keep `move`-mode publication usable when a later retry sees the source already consumed.

**Non-Goals:**
- Re-executing a station, changing fingerprinting/canonicality, or adding a new run state for publication.
- Automatic retry loops for failed publications; failure remains visible until an explicit republish (or a future configured retry policy).
- Checksum generation, checksum configuration changes, full-file content comparison, or recursive directory content hashing. Existing checksum metadata remains compatible but is not a publication gate.
- A standalone publisher binary, network claim protocol, leases, TLS identity, or remote workspace/output-inspection operations in this increment.
- Multi-active daemon coordination beyond the existing single-control-plane deployment model.
- Versioned retention/replacement policies or resolving ambiguous target names produced by different output declarations.

## Decisions

### 1. Split finalization into explicit persistence/publication/routing stages

Finalize becomes an idempotent stage machine persisted on `runs`:

- `finalization_stage`: `publication` → `routing` → `completing` (transient inside the completion transaction) → `complete`; NULL for legacy/not-started finalization.
- `failure_stage`: set to `publication` when required publications fail, `routing` for routing failures, and existing execution/validation stages where available.

On first entry, finalization validates outputs and persists, in one short transaction, log/output artifacts, publication intent rows, and stage `publication`, then returns without copying or moving bytes. Publication intents have deterministic IDs and are inserted idempotently. Publication rows are the durable handoff to the asynchronous worker and the record of which outputs gate completion.

On re-entry with persisted output artifacts and stage `publication` or `routing`, finalization MUST NOT re-stat/re-validate outputs. This is required because a successful `move` publication removes the working-root source; re-validation would incorrectly fail the run after a later publication retry.

After all required publications are `published`, an idempotent `publication → routing` transaction records the canonicality decision (see below), then the downstream plan is built. Final completion uses one transaction that conditionally changes `routing → completing`; a competing finalizer observes zero affected rows and re-reads the run instead of committing. Because the claim and all downstream inserts share the transaction, a crash rolls back to `routing`.

Canonicality moves behind publication. The routing transaction claims the fingerprint if unowned, recognizes the same run's prior claim from legacy/recovery paths, records the election audit once, and persists the run's canonicality. This avoids a publication failure leaving a fingerprint side effect that changes behavior on retry.

Finalize never claims or executes publication work. It returns an expected waiting outcome while a required publication is `pending` or `publishing`. If a required publication is `failed`, Finalize records the aggregate failure reason, transitions the run from `finalizing` to terminal `failed` with `failure_stage=publication` and `finalization_stage=publication`, sets the parent task to `failed`, and returns the sentinel `ErrPublicationBlocked` without repeating the attempt. The dispatcher treats waiting/blocked sentinels as expected states and, once failed, no longer polls the run as active work. After an authorized republish reopens this recoverable run to `finalizing/publication`, the worker executes the queued attempt and the control plane invokes the same finalization path; when all required publications are `published`, routing proceeds exactly once. If publication fails again, the run and task return to `failed`. Validated outputs, logs, and publication history remain queryable throughout.

### 2. Separate publication control from byte execution

The implementation has three narrow parts:

- **Transport-neutral execution (`internal/publication`):** assignment/result types plus verification and file application logic. It has no `internal/store`, database, run, or HTTP dependency. An assignment carries publication/attempt identity, claim token, source path, archive ID, archive-relative target, object kind, mode, effective `on_existing` policy, and recorded source metadata. A result carries outcome, failure stage/reason, verification outcome, observed target identity, and previous target metadata. A checkpoint interface lets the worker persist staging identity before rename; failure to checkpoint aborts the assignment before the target changes.
- **Control plane (`runs` plus store):** uniquely creates intents, performs overwrite-guard checks, atomically claims `pending` records, creates attempt rows, hands assignments to the configured work sink, validates results, and advances finalization. Only this layer writes publication or run records.
- **Async worker (`internal/publisher`):** a bounded worker loop with a per-record archive map and assignment/result interfaces. It imports the execution package and `fileops`, never the store. An in-process adapter wires it to `runs`; a future API-backed adapter can replace that wiring without changing the execution or control semantics.

An atomic control-plane claim transitions `pending → publishing`, increments `attempt_count`, sets `last_attempt_at`, and creates an in-progress `publication_attempts` row with a unique claim token. The worker receives an already-claimed assignment; it never claims from the database. Result submission is idempotent by attempt ID/claim token, and a result for an expired or already-completed attempt cannot overwrite a newer outcome.

Attempt rows are created at claim time and finalized when the result arrives. Before publishing a staged object, the worker invokes the checkpoint interface with its staging identity (device/inode/size for regular files, object identity for directories, link text for symlinks) and the control plane persists it in the attempt. The in-process adapter calls `RecordStagedIdentity`; a future API adapter can expose the same operation. This creates a cheap recovery point around rename without reading file contents. Database transactions cover only metadata operations; none remains open while bytes are copied.

At daemon startup, stale `publishing` rows left by the previous process return to `pending` before workers start. This matches the single-active-control-plane deployment model; live claim rows are otherwise never stolen. `publication_attempts` stores history while `rolling_archive_publications` stores current state and last outcome. Worker concurrency is configurable and defaults to one, preserving the current serial I/O behavior while removing it from the dispatcher.

### 3. Verify cheaply, stage, record identity, then publish

`fileops` gains a verification-aware API that uses `stat`/`readlink` metadata, not file-content reads:

- **Pre-existing target:** a same path/inode (`os.SameFile`), a hardlink with the source inode, or a symlink with the expected link text is an identity match. A matching identity recorded by a successful attempt of the same publication, or the pre-rename staging checkpoint of an interrupted attempt, yields `verified_recorded`. An existing-target identity observed by a failed verify/conflict is evidence of a foreign object and MUST NOT be promoted to a later attempt's baseline. Object-kind or size differences yield `mismatch`. A same-size regular file with no shared or authoritative recorded identity yields `unverified`; cheap metadata cannot prove that two independent files have equal bytes.
- **Target absent or overwrite requested:** `copy` stages a file/directory in the target directory and stats the source before and after staging to detect observable mutation. `symlink` and `hardlink` create a temporary target and checkpoint its identity/link text. A same-filesystem `move` checkpoints the source identity as the expected target identity and renames directly; only a cross-filesystem move uses copy staging followed by source removal. Every path persists the checkpoint before rename, and the postcondition is that the final target has the recorded identity and expected kind/size.
- **Existing target, `verify`:** `mismatch` and `unverified` fail as conflicts without changing the target. This may require an explicit overwrite for a pre-existing same-size file of unknown provenance; that is preferable to silently accepting a stale object.
- **Existing target, `skip`:** without staging, reading the source, or invoking the downstream-overwrite guard, stat the target and record its observed kind/size/identity plus `previous_target_metadata`. Return success with `verification_outcome=skipped_existing`; the control plane marks the publication `published` with `published_at`, so the finalization gate treats it as an intentionally satisfied publication. This is explicitly not byte verification and preserves the legacy first-writer-wins behavior for callers that opt in. If the target does not exist, fall through to normal staging/publication; other stat errors fail the attempt.
- **Existing target, `overwrite`:** the control plane performs the downstream-input guard before assignment; no full-content pre-comparison is needed. The worker stages the replacement, records previous target metadata, and atomically replaces the target. Regular files, symlinks, and hardlinks use same-filesystem rename; directory replacement uses a backup/rename sequence with rollback.
- **Postcondition:** verify existence, kind, size, and operation-specific identity. A publication is marked `published` only after this step or an explicit `skipped_existing` outcome, which is reported separately from verification.

Directory verification remains object-level: root identity/kind and recorded target identity, never recursive child checksums or opening child files. For a directory copy, the staging walk establishes the logical tree and the staged root identity is recorded before rename.

If a crash occurs after rename but before the terminal DB update, recovery stats the target and compares it with the identity persisted before rename. A match completes the same attempt without reading the file. If no identity was persisted or the target differs, recovery reapplies the effective policy rather than assuming success.

For `move`, the source is consumed on success. If a later republish finds the source missing but the publication is already `published` and the target matches recorded size/kind/identity, the operation succeeds as `verified_recorded`. If the target is missing or inconsistent, it fails with `source_missing`/`source_unavailable`; bytes are never reconstructed from another run. Existing checksum metadata may continue to be stored for compatibility, but publication neither computes nor requires it.

### 4. Policy is frozen, with explicit per-request override

`stations.OutputPublish` gains `on_existing` (`verify` default, `overwrite`, or `skip`), normalized and validated at station load. The effective policy is copied into the publication intent so it is frozen with the station revision. A republish request may override it for that attempted operation; the override is recorded on the attempt and does not mutate the station revision.

`skip` deliberately preserves the legacy first-writer-wins outcome for compatibility, but makes it explicit and separately observable through `verification_outcome=skipped_existing`; it is not the default and never masquerades as `verified`. The downstream-input guard is unnecessary for a true no-op `skip` because bytes are not changed, but the action is still audited. Operators may use `verify` to detect divergence or `overwrite` to repair it.

### 5. Republish durably enqueues; it does not copy

`runs.Service.Republish` accepts run ID, optional publication IDs, optional policy override, force flag, reason, and actor. In one short transaction it:

1. requires the run to be `finalizing`, `complete`, or `failed` and ensures validated output artifacts exist (reconstructing missing legacy artifact rows from the frozen station revision/working root when possible, without executing the station);
2. validates every requested publication ID before changing any selected record;
3. rejects the request if any selected record is `publishing` or otherwise ineligible;
4. marks selected `pending`, `failed`, or `published` records as `pending`, preserving their attempt history and recording the effective policy override plus requesting actor/reason; and
5. returns `202 Accepted` with one entry per selected publication and the current run state/stage.

The request never invokes the file worker and does not wait for file movement. The control-plane dispatcher claims queued records asynchronously; at claim time it rechecks the overwrite downstream-input guard because dependencies may have changed since enqueueing. A forced overwrite requires the stored actor and reason and records affected downstream references on the attempt.

Repeated calls are idempotent because publication IDs are deterministic and a record already `pending` is simply reported as queued. If republish targets a run that failed specifically at publication and no other required publication remains failed after enqueue, the same transaction makes the run recoverable again in `finalizing/publication` and returns the parent task to `running`; it does not allocate a run, retry index, or scheduler job. The reopen is conditional on this being the task's latest retry and the task not having independently reached a terminal `completed`/`cancelled` state. A cancelled/completed task or a newer execution retry keeps its own state; the call may still repair archive objects without reviving the old run. Once required publications succeed, the result sink invokes finalization and the run reaches `complete` exactly once. `complete` runs only refresh archive objects, and execution/validation `failed` runs never change state through republication. A forced overwrite that fails the guard becomes a new publication failure and returns the run/task to `failed`, not an HTTP request that has already claimed success.

### 6. Persistence adds lifecycle columns and attempt history

Migration `0006_publication_lifecycle.sql` adds:

- `runs.finalization_stage`, `runs.failure_stage` (nullable text with indexes on blocked/stage values);
- `rolling_archive_publications.on_existing`, `attempt_count`, `last_attempt_at`, `failure_stage`, `verification_outcome`, `previous_target_metadata`, `requested_at`, `requested_by`, and `request_reason` (request fields carry a manual policy override/audit context until the next claim);
- `publication_attempts` with attempt ID, publication ID, attempt number, claim token, state, source/staging/target identity JSON, timestamps, outcome, failure stage/reason, verification outcome, policy, actor/reason, previous/new target metadata, and optional downstream references.

`PublicationRepo` gains idempotent `Ensure`, `EnqueueRetry`, atomic `Claim`, `RecordStagedIdentity`, `CompleteAttempt`, `FailAttempt`, and `RecoverStaleClaims`, plus attempt listing and last-attempt queries. `Claim` writes the in-progress attempt and claim token in the same transaction as the `pending → publishing` transition. `CompleteAttempt` validates that token and updates both attempt and parent in one short transaction. Manual enqueue may transition `failed` or `published` back to `pending`; `MarkPublished` must accept a claimed publication, not only a `pending` one. Existing rows receive `on_existing=verify`, zero attempts, and empty verification/identity history.

### 7. Overwrite guard uses frozen input provenance

Before overwriting, `resolved_input_entries` is queried by physical source path (and, where needed, archive ID + target path) joined to manifests and runs. Existing consumers block overwrite. `force` is only valid with overwrite and requires a reason and authenticated actor; the attempt records affected run/task/retry references. This detects current symlink inputs without scanning working roots.

The guard checks only already-materialized consumers. Runs that select the target after the overwrite legitimately see the new bytes; a future content-generation/versioning policy is out of scope.

### 8. Async worker resolves archives per assignment and has no store dependency

`publisher.Config` receives the full `archive_id → path` map, an optional legacy `ArchiveBase` compatibility fallback, and `Workers` (default 1). `publisher` does not import `internal/store`: it consumes assignments from a work-source interface, persists pre-rename checkpoints through a checkpoint interface, and submits results to a result-sink interface. The in-process adapters in `cmd/veriprocd` connect those interfaces to the `runs` publication coordinator; the worker itself only executes `internal/publication` assignments.

The control-plane dispatcher claims pending records and makes assignments available to the work source. The result sink validates the claim token, persists the attempt/publication outcome, and invokes `runs.Finalize` when the run may advance. The worker never calls `Finalize`, writes run state, or decides retry policy. This removes the former callback/import-cycle concern and gives a direct seam for a future API-backed work source/result sink.

`cmd/veriprocd` starts the worker whenever any archive is configured. Each assignment uses its own `ArchiveID`, closing KI-4. A future standalone agent would run the same worker and execution package with an API client and local archive map; it would not receive the database DSN or any workspace/output-inspection responsibilities in this change.

### 9. API, CLI, and console reuse the same operation

- API: `POST /api/v1/runs/{run_id}/republish`, operator authorization, optional `publication_ids`, `on_existing`, `force`, and `reason`; successful enqueue returns `202 Accepted` with per-publication accepted/queued/current state and run state/stage, never a claim that a copy has finished. Run detail adds `finalization_stage`/`failure_stage`. Publication wire summaries add policy, attempts, last attempt time, failure stage, verification outcome, and previous target metadata.
- CLI: `run republish` resolves the task-scoped reference through existing run resolution, calls only the API, renders accepted/queued states and current run stage, and holds overwrite/force behind the same terminal/`--yes` confirmation model as cancellation. It does not wait for publication.
- Console: TaskPage reads the selected run's artifacts through a new gateway artifact relay, offers repeat publication to operators only when validated outputs exist, and sends policy/force/reason through a gateway route that resolves `(task_id, retry_index)` to the upstream run and writes an audit record. The gateway relays `202 Accepted`; the page shows queued state and polling observes the eventual outcome.

Actor identity comes from `auth.PrincipalFromContext` when authentication is enabled and falls back to the existing anonymous subject otherwise. API publication attempts use that subject; console requests additionally retain the console audit row.

### 10. The publication outcome log is control-plane-owned, separate from processor output

The control plane writes `<working_root>/logs/publication.log` when an attempt reaches its terminal outcome. The worker never writes this file and the station process's stdout/stderr files are never modified after finalization. This preserves `run_out.log` and `run_err.log` as the station process's output.

The log is append-only, with one line per terminal publication attempt (not one line per file in a directory). The line is structured key/value text and contains:

- UTC completion timestamp, `run_id`, `task_id`, `retry_index`, `publication_id`, and `attempt`;
- `output` (the published output/target name), `archive`, `target_dir` (the resolved archive directory), and `target` (the full target path);
- `mode` (`copy`, `move`, `hardlink`, or `symlink`) and effective `on_existing`;
- `state` (`published` or `failed`) and `verification` (`verified`, `verified_recorded`, `skipped_existing`, `unverified`, `blocked`, etc.);
- `failure_stage` and `failure_reason` when present.

For example:

```text
2026-12-12T20:36:22Z run=run-... task=ghgrem-.../r0 retry=0 publication=pub-... attempt=1 output="result.nc" archive=rolling-orbit target_dir="/archive/..." target="/archive/.../result.nc" mode=hardlink on_existing=verify state=published verification=verified
```

The control plane appends only when `CompleteAttempt` actually transitions the attempt from `in_progress`; duplicate delivery of an already-recorded result MUST NOT append a second line. Log write failure is reported through the daemon logger but MUST NOT roll back or reverse the durable publication outcome. The file is registered as logical type `log` with a deterministic artifact ID and file type `PUBLICATION_LOG`, and its artifact size is refreshed after each append so existing run-log API/CLI listing can retrieve it.

Task outcome versus attempt history: the file preserves historical attempts, including failed attempts followed by a successful republish. Clients that need only current state continue to use publication summaries; the log is a convenience audit artifact, not the authoritative store.

## Risks / Trade-offs

- **[Risk] Metadata-only verification cannot prove two independent same-size files contain identical bytes** → report `unverified` and fail closed under `verify`, with explicit `overwrite` as the repair path. No checksum generation or full-content reads are introduced for multi-gigabyte outputs.
- **[Risk] `skip` can preserve a stale target and release downstream processing** → keep it non-default, require explicit station/request configuration, and expose a separate `skipped_existing` outcome and audit policy so it cannot be mistaken for verified publication.
- **[Risk] Directory overwrite is not one atomic syscall** → stage fully first, use backup/rename with rollback on the second rename, and record outcomes. A crash after the first rename is recoverable because the publication remains claimed and startup recovery re-runs verification/apply.
- **[Risk] `move` retry cannot restore bytes if the target is later damaged and the source is gone** → report `source_unavailable`; do not claim success or fabricate a copy from another run.
- **[Risk] Blocked finalization is not terminal `failed`** → console/API explicitly show `finalization_stage=publication`; dispatcher recognizes the sentinel to avoid log/retry storms. Operators can still cancel/delete under existing policies.
- **[Risk] Upgrade changes behavior for identical target names** → defaults to `verify`; document expected conflicts and same-size `unverified` outcomes, and show `on_existing: overwrite` as the explicit remediation. Existing `published` rows keep their history and are not re-copied.
- **[Risk] An in-process worker still shares the daemon's process and kernel failure domain** → dispatcher work no longer waits for copies, but NFS/kernel stalls may still affect the process. The assignment/result boundary allows a later API-only process on a filesystem host without changing lifecycle semantics.
- **[Risk] Pending publications can accumulate while the worker is unavailable or slower than producers** → keep them durable, bound worker concurrency, expose queue depth/oldest-age metrics, and defer dispatch backpressure to a follow-up policy rather than hiding work in memory.
- **[Risk] Overwrite mutates symlink inputs of runs already materialized** → default deny from manifest provenance; force requires reason and actor and records affected consumers.
- **[Risk] Two finalizers race on routing** → conditional `routing → completing` inside the completion transaction; all state/task/provenance writes remain in that transaction.
- **[Risk] Concurrent manual and automatic attempts** → atomic claim conditional on state; losing caller receives a conflict for that publication and performs no filesystem effect.

## Migration Plan

1. Ship migration `0006_publication_lifecycle.sql`; it is additive and backfills existing publication rows with `on_existing=verify`, zero attempt count, and no synthetic attempts. Existing `published` rows remain authoritative history.
2. On daemon startup, recover stale `publishing` claims by returning them to `pending` before starting dispatcher/publisher workers. Existing `finalizing` runs enter the new stage machine with NULL stage; their already-decided canonical fingerprint ownership is recognized by run ID rather than misclassified.
3. Deploy configuration/documentation updates. Configure `publisher.workers` only if more than the default single worker is required, and ensure the worker receives the full archive map. No checksum setting is added. Operators who require repeated-generation replacement opt in with `on_existing: overwrite`; deployments intentionally retaining legacy first-writer-wins must select `skip` explicitly, understanding that publication then reports `skipped_existing`. Rolling deployments do not rewrite station files automatically.
4. Validate with unit/integration tests and the scene E2E rerun: finalization must return without copying, the worker must resolve each record's archive, and the second run must either fail publication with a conflict/`unverified` outcome (default) or replace the archive object under `overwrite` while keeping publication/attempt rows correct.

**Rollback:** the added tables/columns are harmless to the previous binary, but new publication states and records are not understood by it. Stop the daemon before rollback and restore a pre-migration database backup if publication records changed; otherwise reset `publishing` rows to `pending` and accept legacy first-writer-wins behavior until the fix is redeployed. Do not let two binary versions process the same finalizing run.

## Open Questions

None. Outstanding choices (policy name, failure taxonomy values, and attempt retention) are fixed by this design; attempt pruning can follow the existing retention-policy conventions without changing the specified behavior.
