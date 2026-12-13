# Proposal

## Why

Rolling-archive publication is currently a fire-and-forget side effect inside run finalization. `fileops.PublishObject` treats an existing target as success after `os.Stat` alone, so a stale archive object is silently reported as `published` even when its bytes differ from the newly validated output. Publication failures fail the whole executed run, and the only recovery is a task retry that re-executes the station in a new working root. This was observed in the scene E2E flow: a repeated run with the same generation version produced a new CSM artifact, but the rolling archive kept the old file while the publication record said `published`.

Publication needs to become a first-class, durable, retryable stage with explicit existing-target policy and a run-scoped "repeat publishing" operation, so operators can repair archive contents without re-running science processing. Large outputs also make synchronous copying inside finalization unacceptable: publication must run asynchronously without occupying the dispatcher, while retaining a narrow execution boundary that can later move to an API-only publisher on a filesystem host.

## What Changes

- **Durable, asynchronous publication stage.** Persist publication intent before any filesystem effect and return from finalization without copying bytes. A bounded publication worker executes `pending` records through `publishing` to `published` or `failed`; the control plane persists attempt count, timing, failure, and verification outcome. A terminal publication failure transitions the run and task to `failed` with `failure_stage=publication`, leaving no work presented as actively running. An audited republish may reopen only this recoverable failure class to `finalizing`; successful worker results resume routing/completion exactly once.
- **Explicit existing-target policy without checksumming.** A new per-output `publish.on_existing` policy controls an existing target: `verify` (default) accepts only cheap identity/size evidence and fails on `mismatch` or same-size `unverified`; `overwrite` atomically replaces and records it; `skip` deliberately preserves the legacy leave-existing behavior. `skip` completes a successful publication with a distinct `skipped_existing` outcome and existing-target metadata, without claiming the bytes match. An absent target is published normally under all policies. No checksum generation, checksum configuration, or full-file content reads are added.
- **Run-scoped repeat publication.** New operator-authorized `POST /api/v1/runs/{run_id}/republish` operation that enqueues publication for validated artifacts without a new run/retry index, station execution, fingerprint/canonicality change, or duplicate downstream tasks. It returns `202 Accepted` after durable enqueueing rather than waiting for file movement, accepts an optional `on_existing` override and publication filter, and causes finalization to resume when a publication block clears. Re-publication of a `complete` run refreshes archive objects only.
- **Publication lifecycle visibility.** Expose `finalization_stage`/`failure_stage` on run detail and publication attempt metadata (state, attempts, last attempt, failure reason/stage, verification outcome) on artifact publication summaries, including queued/pending work.
- **Publication outcome log.** Write an append-only, control-plane-owned `logs/publication.log` for every run with publication intents. Each terminal attempt records the output name, archive target directory and full target path, publication mode, effective policy, attempt number, result state, verification outcome, and failure stage/reason when applicable. `run_out.log` and `run_err.log` remain processor-only logs; publication events are never appended to them. The publication log is registered as a log artifact so it is queryable through existing run/log APIs.
- **API, CLI, console.** Add `veriproc run republish <task_id>/r<retry_index>` with `--on-existing verify|overwrite` and `--publication` selection, and a console operator action with overwrite confirmation, gateway endpoint, and audit. The station view also offers a group **repeat publish selected** action over explicitly selected runs, with per-run queued/error outcomes. Both present the accepted/queued operation and subsequent observed publication outcomes without holding a request open for a large copy.
- **Decoupled async publisher.** The worker resolves the archive base per publication `ArchiveID` (closing KI-4) and uses the same verification semantics as the control plane. It starts in-process with bounded concurrency, defaults to one worker, and has no store/database dependency: narrow assignment/result interfaces permit a later API-only publisher on a filesystem host without changing run or persistence semantics.
- **Downstream-input protection.** Overwriting a target already selected as an input by an existing downstream run is refused by default, with an explicit force override and audit, because downstream working-root inputs are symlinks into the archive.

## Capabilities

### New Capabilities

None. Publication behavior is already owned by existing capabilities; this change modifies their requirements rather than introducing a parallel capability.

### Modified Capabilities

- `architecture`: run finalization/publication sequencing, publication declaration and target modes, publication idempotency/metadata, asynchronous recovery, and downstream-input safety.
- `persistence`: publication record lifecycle, attempt/verification columns, migration, idempotent insert/claim semantics, and run stage fields.
- `domain-model`: rolling-archive/publication failure semantics and the independence of publication retry from execution retry.
- `api`: new run-scoped republish endpoint, publication attempt representation, and run-detail stage fields.
- `cli`: new `run republish` command and output/exit-code behavior.
- `console`: repeat-publication action on the task/run page, station-view multi-select repeat publish with per-run outcomes, gateway relay, authorization, and audit.
- `cli`: `run republish` exposes `publication.log` through the existing log artifact surface; processor stdout/stderr remains unmodified.
- `verification`: publication outcome log contents, retry history, idempotency, and processor-log separation.
- `verification`: idempotent publication, conflict/overwrite, crash recovery, retry-without-re-execution, and downstream-protection scenarios.

## Impact

- **Affected layers:** REST API, CLI, console (gateway + web UI), persistence, finalization/recovery, and an asynchronous publisher worker with a store-independent execution boundary. No executor, scheduler, checksum-policy, or standalone publisher-protocol changes in this increment.
- **Code:** `internal/fileops`, `internal/runs/finalize.go` and recovery paths, publication control and transport-neutral execution logic, `internal/publisher`, `internal/stations` publish validation, `internal/store` migration and repositories, `internal/httpapi`, `cmd/veriproc`, `internal/console`, `webapp/src/pages/TaskPage.tsx` and API client.
- **Compatibility:** existing `rolling_archive_publications` and `runs` rows are migrated in place. The existing-target default changes from silent acceptance to `verify` (conflict or `unverified` without identity evidence). `on_existing: overwrite` and explicit `skip` are opt-in per station output or per republish request; `skip` intentionally preserves first-writer-wins behavior and is distinguishable from verified publication. Existing checksum metadata remains compatible and informational; publication neither computes nor requires it.
- **Documentation:** update `docs/docs/06-stations.md` publication semantics, `02-architecture.md`, `08-cli.md`, `09-rest-api.md`, `11-operations.md`, `14-data-model-reference.md`, and close KI-4 in `15-known-issues.md`. Document the control-plane-owned `logs/publication.log` format and the processor-only semantics of `run_out.log`/`run_err.log`. Document that deep checksum/content verification is deferred because outputs can be multi-gigabyte.
