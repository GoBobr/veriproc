# Spec Delta

## ADDED Requirements

### Requirement: Publication Attempt Claims

The control plane SHALL atomically claim publication attempts so that at most one assignment executes a given publication at a time. A claim MUST transition the record to `publishing` and increment its attempt count; competing control-plane dispatchers MUST observe the claim and skip it. Failed publications SHALL remain retryable, and stale `publishing` claims SHALL be recoverable after restart without creating a new logical publication identity.

#### Scenario: Competing dispatchers do not double publish
- **GIVEN** a pending publication and two control-plane dispatchers attempting to claim it
- **WHEN** both claims execute
- **THEN** exactly one claim succeeds and only one assignment is handed to a publication worker

#### Scenario: Failed publication retryable
- **GIVEN** a publication in `failed` state with a recorded failure
- **WHEN** an authorized retry claims it
- **THEN** the same publication identity transitions through `publishing` and the attempt count increases

#### Scenario: Stale claim recovered
- **GIVEN** a publication left in `publishing` by a terminated worker
- **WHEN** recovery runs
- **THEN** the record becomes claimable again without a duplicate logical publication row

### Requirement: Publication Execution Handoff

The store-backed control plane SHALL be the only component that creates intents, claims attempts, records worker outcomes, and advances run finalization. Publication workers SHALL receive already-claimed assignments and return outcomes without store access. Persisted intents SHALL be the durable handoff across worker or daemon restart.

#### Scenario: Worker result is recorded by control plane
- **GIVEN** a worker that has completed an assignment
- **WHEN** it returns the outcome and observed target identity
- **THEN** the control plane records the attempt and publication state and no worker writes the database

#### Scenario: Pending work survives worker restart
- **GIVEN** persisted pending publications and an unavailable publication worker
- **WHEN** the worker or daemon restarts
- **THEN** the same publication identities remain claimable and no replacement publication rows are created

#### Scenario: File movement holds no database transaction
- **GIVEN** a large copy publication in progress
- **WHEN** the worker reads the source and writes the staging target
- **THEN** no database transaction remains open across those filesystem operations

### Requirement: Run Publication Stage Persistence

Run records SHALL persist `finalization_stage`, `failure_stage`, and failure reason. A terminal publication failure SHALL set the run and task to `failed`, retain the publication cursor, and survive restart without becoming active work. Only an audited same-run republish may reopen it when no required publication remains failed; final completion clears active failure data while preserving attempts.

#### Scenario: Publication-failed run survives restart
- **GIVEN** a run in `failed` with `failure_stage=publication` and `finalization_stage=publication`
- **WHEN** the backend restarts
- **THEN** the run and its stage/failure metadata remain failed and eligible for an explicit publication retry without being polled as active execution

#### Scenario: Republish reopens publication-failed run
- **GIVEN** a terminally publication-failed run with a failed publication
- **WHEN** an authorized overwrite republish is accepted
- **THEN** the same run becomes `finalizing` with its publication stage retained and no new run or scheduler job is created

#### Scenario: Completion clears active failure marker
- **GIVEN** a publication-failed run whose required publications subsequently all publish after an accepted same-run republish
- **WHEN** finalization completes
- **THEN** the run becomes `complete` and no active publication failure marker or failure reason remains

## MODIFIED Requirements

### Requirement: Publication Persistence

The rules in this requirement are normative and SHALL be satisfied by the implementation.

#### Scenario: Publication is idempotent after crash

- **GIVEN** a persisted publication intent and a crash after the target bytes were created but before the publication was marked `published`
- **WHEN** publication is retried
- **THEN** the existing target is verified against the source and the same publication record reaches `published`, with no duplicate logical publication

#### Scenario: Target path has no implicit station directories

- **GIVEN** a publication with no configured subpath
- **WHEN** the target path is stored
- **THEN** it resolves to the published filename at the archive root with no station-derived prefix

#### Scenario: Publication before dependent downstream commit

- **GIVEN** a downstream task that consumes a published artifact
- **WHEN** the downstream task is committed
- **THEN** the publication record it depends on has already committed successfully

**Additional normative rules for this requirement:**

*Implementation status:* the implemented table enforces `UNIQUE(artifact_id, archive_id, target_path)` and stores `target_path` relative to the archive root, including publication mode, effective `on_existing` policy, publication state, attempt count, last-attempt timestamp, failure stage/reason, verification outcome, and previous-target metadata when replaced. Attempts record observed staging/target identity without computing checksums. Archive resolution is per assignment; the former single-archive-base limitation is removed.
Publication records MUST link exactly one source artifact to exactly one target rolling archive, and `target_path` MUST be interpreted relative to the selected archive root, by default resolving to the published filename at that root; additional directory segments MUST come only from an explicit persisted publication subpath or equivalent station policy, without implicit station-derived directory prefixes. `(source_artifact_id, rolling_archive_id, target_path)` MUST be unique. Publication MUST be idempotent: publication intent MUST be durable before filesystem effects, and if bytes are created before the terminal database commit, recovery MUST verify the existing target and record or validate the publication without creating a duplicate logical publication. Source artifact, producing run, archive identifier, target path, object kind, and publication mode MUST be immutable once publication succeeds; publication state, effective policy, failure reason/stage, retry count, verification outcome, replacement metadata, observed filesystem identity, and timestamps MAY change while pending or being retried. Publication verification MUST NOT compute checksums or read file contents solely to compare target bytes. Publication records required for downstream consumption MUST be committed before dependent downstream tasks are committed. Publication MUST NOT change the producing-run identity of the source artifact, and published bytes removal MUST NOT remove the source artifact record. Directory publication identifies one logical published directory root and may copy, move, or (under deployment policy) symlink the tree; recursive hardlinking or per-child checksum verification is not required.
