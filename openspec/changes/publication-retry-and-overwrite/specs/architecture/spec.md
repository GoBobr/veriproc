# Spec Delta

## ADDED Requirements

### Requirement: Publication Attempt Lifecycle

The control plane SHALL persist publication intent before any filesystem effect and process each publication independently through `pending`, `publishing`, and a terminal `published` or `failed` state. Each publication record SHALL carry attempt count, last-attempt timestamp, last failure stage and reason, and verification outcome. Recovery SHALL make an abandoned `publishing` attempt retriable without creating a duplicate logical publication.

#### Scenario: Intent precedes filesystem effect
- **GIVEN** a validated output requiring publication
- **WHEN** publication begins
- **THEN** a durable publication record exists before the archive target is created or replaced

#### Scenario: Abandoned attempt is recoverable
- **GIVEN** a publication left in `publishing` by a backend crash
- **WHEN** recovery runs
- **THEN** the same publication record becomes retriable without a second logical publication for the same artifact, archive, and target

#### Scenario: Attempts are independently reportable
- **GIVEN** an output definition with multiple published objects
- **WHEN** one object publication fails and another succeeds
- **THEN** each publication exposes its own state, attempts, and failure detail

### Requirement: Publication Outcome Log

For every run with publication intents, the control plane SHALL append one line per terminal attempt to `<working_root>/logs/publication.log`. The line SHALL identify the output name, archive target directory/path, publication mode, policy, attempt, and result or failure details. The publication worker and station process SHALL NOT write this file; publication SHALL NOT modify `run_out.log` or `run_err.log`.

#### Scenario: All published outputs are recorded
- **GIVEN** a run with multiple validated outputs published to an archive
- **WHEN** each publication reaches a terminal outcome
- **THEN** `logs/publication.log` contains one line per publication with the output name, resolved target directory, full target path, mode, `on_existing`, and result
- **AND** a successful result includes `state=published` and its verification outcome

#### Scenario: Failed attempt and retry are logged
- **GIVEN** a publication that fails under `verify` and is later repaired by an overwrite republish
- **WHEN** the retry reaches a terminal outcome
- **THEN** the log contains a failed attempt line with failure stage and reason followed by the successful attempt line
- **AND** the historical attempt lines remain distinct

#### Scenario: Duplicate result is not logged twice
- **GIVEN** a terminal publication attempt whose result is delivered twice
- **WHEN** the second result is processed
- **THEN** the durable outcome is unchanged and `publication.log` contains one line for that attempt

#### Scenario: Interrupted attempt is logged on recovery
- **GIVEN** a publication attempt left `in_progress` by a stopped backend
- **WHEN** startup recovery returns the publication to `pending`
- **THEN** `publication.log` records the interrupted attempt as failed with `failure_stage=recovery`
- **AND** repeated recovery does not append duplicate lines

#### Scenario: Processor logs are not modified
- **GIVEN** a run whose station process has completed and whose outputs are published later
- **WHEN** publication attempts complete
- **THEN** neither `logs/run_out.log` nor `logs/run_err.log` receives publication events
- **AND** `logs/publication.log` is exposed separately as a log artifact

### Requirement: Asynchronous Publication Execution

Finalization SHALL persist publication intents and return without copying or moving artifact bytes. A bounded asynchronous worker SHALL execute claimed assignments so publication I/O does not occupy the dispatcher. Worker concurrency SHALL be configurable and default to one.

#### Scenario: Finalization does not copy bytes
- **GIVEN** a validated multi-gigabyte output requiring copy publication
- **WHEN** finalization records the publication intent
- **THEN** it returns without creating the archive target and the run waits at the publication stage

#### Scenario: Slow publication does not block dispatch
- **GIVEN** a publication assignment whose file operation is still in progress
- **WHEN** the dispatcher processes other ready runs
- **THEN** their dispatch and polling continue independently of the publication worker

#### Scenario: Worker concurrency is bounded
- **GIVEN** many pending publications and a configured worker concurrency of one
- **WHEN** the publisher processes them
- **THEN** at most one assignment executes at a time

### Requirement: Store-Independent Publication Worker

The publication worker SHALL receive transport-neutral assignments and return outcomes without accessing the database, store repositories, run state, or archive policy decisions. The control plane SHALL own claims, policy, attempts, and finalization transitions. The in-process assignment/result boundary SHALL permit a later API-only worker without changing publication semantics.

#### Scenario: Worker executes an assignment only
- **GIVEN** a claimed publication with source, archive-relative target, mode, and policy
- **WHEN** the worker executes it
- **THEN** it returns the observed outcome and target metadata without writing publication or run records

#### Scenario: Transport can be replaced
- **GIVEN** the in-process worker adapter
- **WHEN** an API-backed work source and result sink are supplied
- **THEN** the same worker executes assignments without requiring a store dependency or changes to finalization semantics

### Requirement: Publication Postcondition Verification

The backend SHALL NOT treat target existence as publication success. Postconditions SHALL use object kind, size, filesystem identity, symlink target, and previously recorded target identity. This change MUST NOT compute checksums, add checksum configuration, or read file contents solely to verify publication. A same-size regular file without identity evidence MUST NOT be assumed identical.

#### Scenario: Existing stale target is not success
- **GIVEN** an archive target with a different size than the validated source
- **WHEN** publication verifies the target
- **THEN** the outcome is a mismatch and the target is not accepted as success

#### Scenario: Same-size target without identity evidence is not success
- **GIVEN** an existing regular-file target with the same size as the source but no shared or recorded filesystem identity
- **WHEN** publication verifies it under `verify`
- **THEN** the outcome is `unverified`, the target is unchanged, and publication does not report success

#### Scenario: Existing identical target is idempotent success
- **GIVEN** a target sharing the source filesystem identity or matching the identity recorded by the same publication
- **WHEN** publication verifies the target
- **THEN** the publication is marked `published` without copying bytes or creating a duplicate logical archive entry

#### Scenario: Directory verification avoids recursive digest
- **GIVEN** a directory output and a target recorded as the successful target of the same publication
- **WHEN** publication verifies the directory target
- **THEN** verification uses object-level identity without opening file contents or computing per-child checksums

### Requirement: Existing Target Policy

Each output `publish` declaration SHALL support `on_existing` values `verify` (default), `overwrite`, and `skip`; invalid values MUST be rejected by station validation. `verify` MUST fail a differing or unverifiable target without changing it. `overwrite` MUST replace it atomically for regular files and record previous metadata. An absent target SHALL be published and verified normally under every policy.

#### Scenario: Default policy rejects mismatch
- **GIVEN** an output with no `on_existing` setting and an existing archive target with a different size
- **WHEN** publication runs
- **THEN** the publication is recorded as failed with a conflict outcome and the archive target is unchanged

#### Scenario: Overwrite replaces a stale target
- **GIVEN** an output configured with `on_existing: overwrite` and an existing archive target whose content differs or cannot be cheaply established
- **WHEN** publication runs
- **THEN** the target is atomically replaced from the validated source and the replacement is recorded

#### Scenario: Invalid policy rejected
- **GIVEN** an output with `on_existing: ignore`
- **WHEN** station configuration is validated
- **THEN** validation fails and names the unsupported value

### Requirement: Explicit Existing Target Skip

`on_existing: skip` SHALL leave an existing target untouched and complete the publication successfully with `verification_outcome=skipped_existing`. It SHALL record existing target metadata without asserting source equality, SHALL NOT invoke the overwrite guard, and SHALL be distinguishable from verified publication. An absent target SHALL follow normal publication.

#### Scenario: Skip preserves an existing target explicitly
- **GIVEN** an output configured with `on_existing: skip` and an existing target of any object kind
- **WHEN** publication runs
- **THEN** no staging or target mutation occurs and the same publication reaches `published` with `verification_outcome=skipped_existing`, success recorded separately from byte verification, and the existing target metadata

#### Scenario: Skip publishes an absent target
- **GIVEN** an output configured with `on_existing: skip` and no existing target
- **WHEN** publication runs
- **THEN** the target is created and verified using the normal publication postcondition

### Requirement: Publication Failure Requires Recovery

When a required publication fails, Finalize SHALL mark the run `failed` with `failure_stage=publication` and a queryable reason; the parent task SHALL also become `failed`. No downstream tasks may be created from unpublished data. Persisted execution artifacts stay inspectable, and publication retries MUST NOT re-execute the run.

#### Scenario: Publication failure blocks downstream without appearing active
- **GIVEN** validated outputs whose required publication fails
- **WHEN** finalization is evaluated
- **THEN** the run and task are `failed` with publication failure metadata and no dependent downstream task is committed
- **AND** station summaries and task queries do not count the run as active work

#### Scenario: Failure is distinguishable from execution failure
- **GIVEN** a run blocked at publication
- **WHEN** the run is queried
- **THEN** its state is `failed` and its stage/failure metadata identifies publication rather than scheduler execution or output validation

#### Scenario: Audited republish reopens only publication failure
- **GIVEN** a run that failed at publication and an execution-failed run
- **WHEN** an authorized republish is accepted
- **THEN** only the publication-failed run returns to `finalizing/publication` and its task to `running`, without a new run, retry index, or scheduler job
- **AND** the execution-failed run keeps its terminal state and failure history

### Requirement: Run-Scoped Republication

An authorized caller SHALL be able to enqueue repeat publication for a run's validated artifacts without a new run, retry index, station execution, fingerprint/canonicality change, or duplicate downstream task. It SHALL be available for `finalizing`, `complete`, and `failed` runs with validated outputs, support publication selection and audited `on_existing` override, and resume finalization idempotently when a publication block clears. The request SHALL NOT wait for file movement to finish.

#### Scenario: Resume finalization after repair
- **GIVEN** a run and task in `failed` with `failure_stage=publication` and `finalization_stage=publication`
- **WHEN** an authorized republish reopens the same run and the worker completes every required publication
- **THEN** the run resumes finalization and reaches `complete` with downstream tasks created exactly once

#### Scenario: Republish a complete run
- **GIVEN** a completed run with validated published artifacts and a stale archive target
- **WHEN** an authorized republish using `on_existing: overwrite` is accepted and executed
- **THEN** the archive target is replaced and no new run, task, or downstream routing record is created

#### Scenario: No validated outputs cannot be republished
- **GIVEN** a run whose outputs were never validated
- **WHEN** republication is requested
- **THEN** the request is rejected and no publication is attempted

### Requirement: Overwrite Downstream Input Guard

Before overwriting an existing publication target, the backend SHALL determine whether an existing run has selected that target as an input. If so, overwrite MUST be refused by default. An explicit force override MAY permit it, but the override, actor, reason, and affected downstream references MUST be recorded. Default refusal MUST NOT mutate existing downstream working-root inputs.

#### Scenario: Overwrite of downstream input refused
- **GIVEN** a publication target already recorded as an input of another run
- **WHEN** overwrite is requested without force
- **THEN** the publication fails without changing the target and identifies the downstream dependency

#### Scenario: Forced overwrite is audited
- **GIVEN** the same downstream dependency
- **WHEN** an authorized caller forces overwrite with a reason
- **THEN** the target is replaced and the override, actor, reason, and affected references are durably recorded

## MODIFIED Requirements

### Requirement: Publication idempotency and metadata

Publication MUST be idempotent: retrying finalization MUST NOT create duplicate logical archive entries.
The backend MUST record publication metadata including source artifact, target rolling archive, target path, publication mode, object kind, size when available, checksum metadata when available under the integrity policy, timestamp, attempt count, last-attempt timestamp, failure stage/reason, and verification outcome. `skipped_existing` MUST be represented distinctly from verified/mismatch/unverified outcomes while the publication remains successful for finalization.

#### Scenario: Idempotent republication
- **GIVEN** a run finalized twice due to retry after partial failure
- **WHEN** publication runs the second time
- **THEN** no duplicate logical archive entries are created

#### Scenario: Async worker single-base limitation
- **GIVEN** a pending-publication assignment whose `ArchiveID` names an archive different from the worker's default base
- **WHEN** the asynchronous worker resolves it
- **THEN** the worker writes it under the archive identified by the assignment, closing the former Known Issue

**Additional normative rules for this requirement:**

Directory publication MUST NOT require per-child checksum verification before copy, move, or symlink publication succeeds.
Retention cleanup in a rolling archive MUST NOT delete the artifact record or the original working-root output unless a separate retention policy explicitly allows working-root cleanup.

Implementation status: finalization only persists intents; the control plane and asynchronous worker share transport-neutral publication execution and verification semantics, while only the control plane records lifecycle state. Archive resolution is per assignment and the former single-archive-base limitation is removed.

### Requirement: Run lifecycle states

The implementation MUST define an internal run state machine with the states `pending` (task accepted, run not yet materialized for dispatch), `preparing` (working root, manifests, and job order being created), `ready` (preparation finished, queued for scheduler submission), `dispatched` (scheduler accepted the job, waiting for runtime start), `running` (job executing), `finalizing` (scheduler finished, backend validating outputs and routing)

#### Scenario: Terminal state stability
- **GIVEN** a run in state `complete`
- **WHEN** any lifecycle pass observes the run
- **THEN** the state remains `complete`

#### Scenario: Idempotent re-entry of preparing
- **GIVEN** a run interrupted in state `preparing`
- **WHEN** the backend restarts and reconciles
- **THEN** the run re-enters `preparing` safely, reconciling filesystem and DB, and continues or fails deterministically

#### Scenario: Publication failure is recoverable without re-execution
- **GIVEN** a run in `failed` with `failure_stage=publication` and `finalization_stage=publication`
- **WHEN** an authorized same-run republish is accepted
- **THEN** the run may re-enter `finalizing` at publication without a new run or scheduler job
- **AND** successful publication resumes completion exactly once

**Additional normative rules for this requirement:**

`complete` (outputs validated, canonical completion decision recorded), `failed` (execution or validation failed irrecoverably, or publication failed pending an explicit recovery action), and `cancelled` (operator or system cancelled).
The states are normative unless an implementation documents an equivalent model with the same recovery semantics.
`pending`, `preparing`, `ready`, `dispatched`, `running`, and `finalizing` MUST be idempotent to re-enter; `complete`, `failed`, and `cancelled` are stable terminal states. A `failed` run MUST NOT be revived by scheduler polling, reconciliation, or ordinary task retry creating a new run. The sole same-run exception is an audited republication of a run whose `failure_stage=publication` and whose execution artifacts were already validated: when enqueued work leaves no required publication failed, it MAY transition the same run back to `finalizing/publication` and the parent task to `running`, without changing run identity, working root, fingerprint, or creating a scheduler job.
The API MAY expose a simplified subset, but the backend MUST preserve enough internal distinction to recover correctly.

Implementation status: there is no separate `dispatching` or `orphaned` state in the current implementation; submission uncertainty between scheduler acceptance and job-record persistence is covered by stale-observation reconciliation for `dispatched`/`running` runs, not by a dedicated run state.
