# Spec Delta

## ADDED Requirements

### Requirement: Run Republication Endpoint

`POST /api/v1/runs/{run_id}/republish` SHALL enqueue publication for validated artifacts without allocating a run or job. It MAY select publication IDs, set `on_existing`, and supply `force` with a reason. Success SHALL return `202 Accepted` with one accepted entry per selected publication and current run state/stage; it SHALL NOT wait for file movement or claim completion. Rejected requests MUST cause no filesystem effects.

#### Scenario: Authorized republish queues outcomes
- **GIVEN** a run with validated artifacts and publication records
- **WHEN** an authorized caller posts a valid republish request
- **THEN** the response is `202 Accepted`, contains one accepted entry per selected publication with its queued/current state, and no new run, task, or scheduler job exists

#### Scenario: Publication-failed run completes after accepted work
- **GIVEN** a run in `failed` with `failure_stage=publication`, `finalization_stage=publication`, and one failed required publication
- **WHEN** an authorized republish is accepted
- **THEN** the response reports the same run reopened to `finalizing/publication` without a new run or job
- **AND** after the asynchronous worker successfully publishes the record, run/task queries reflect `complete`/`completed` and clear the active failure

#### Scenario: Unknown publication identifier rejected
- **GIVEN** a valid run and a request naming a publication that does not belong to it
- **WHEN** the request is validated
- **THEN** the request fails and no selected publication is attempted

#### Scenario: No validated outputs rejected
- **GIVEN** a run whose outputs were never validated
- **WHEN** republication is requested
- **THEN** an invalid-state response is returned and no publication is attempted

#### Scenario: Concurrent publication attempt rejected
- **GIVEN** a publication already in `publishing` state
- **WHEN** a second republish request selects it
- **THEN** the operation reports a conflict for that publication and does not perform concurrent filesystem effects

#### Scenario: Accepted response does not claim completion
- **GIVEN** a large copy publication that has only been enqueued
- **WHEN** the `202 Accepted` response is returned
- **THEN** it does not report the publication as `published` and subsequent artifact/run queries expose its pending or terminal outcome

### Requirement: Publication Attempt Representation

Publication summaries SHALL expose state, effective `on_existing`, attempt count/timestamps, failure stage/reason, verification outcome, and replacement/skipped-target metadata. Verification outcomes SHALL distinguish `verified`, `verified_recorded`, mismatch, same-size `unverified`, and `skipped_existing` without checksum computation. Counts of published, pending, and failed publications SHALL remain available.

#### Scenario: Failed conflict is inspectable
- **GIVEN** a publication that failed because an existing target differed or could not be verified without content reads
- **WHEN** the artifact or run representation is queried
- **THEN** the publication summary exposes `failed` state, conflict or `unverified` outcome, failure stage, and attempt count

#### Scenario: Replaced target metadata is inspectable
- **GIVEN** a publication that overwrote an existing target
- **WHEN** the publication summary is queried
- **THEN** it exposes the previous target metadata and the replacement verification outcome

#### Scenario: Skipped target is inspectable
- **GIVEN** a publication using `on_existing: skip` against an existing target
- **WHEN** the publication summary is queried
- **THEN** it exposes successful state, `skipped_existing` verification outcome, effective `skip` policy, and the preserved target metadata without claiming a byte match

### Requirement: Publication Outcome Log

For a run with publication intents, existing run and artifact/log endpoints SHALL expose the control-plane-owned `publication.log` as logical type `log`, file type `PUBLICATION_LOG`. Its content SHALL provide output name, archive target directory/path, mode, effective policy, attempt, result, and failure details for every terminal publication attempt.

#### Scenario: Publication log is retrievable through existing APIs
- **GIVEN** a run whose outputs have been published
- **WHEN** the run's log artifacts or artifact metadata are queried
- **THEN** `publication.log` is listed as a log artifact with its current size and retrievable path/content
- **AND** its content contains the required fields for every published output

#### Scenario: Publication history includes failures and retries
- **GIVEN** a failed publication followed by a successful retry
- **WHEN** `publication.log` is retrieved
- **THEN** it contains both terminal attempt records with their outputs, target locations, modes, and results
- **AND** the processor's `run_out.log` and `run_err.log` do not contain those publication events

## MODIFIED Requirements

### Requirement: Run Detail Representation

Run detail MUST include all run summary fields plus working-root path subject to access policy, job-order artifact identifier when present, manifest identifier when present, processing fingerprint or reference subject to access policy, instance configuration revision when available, generator identities when available, active job, job summaries, finalization summary, failure reason, publication stage/failure metadata, and lifecycle timestamps.

#### Scenario: Internal State Diagnostics
- **GIVEN** a run in a reconciliation or finalization phase
- **WHEN** the run detail is retrieved
- **THEN** the simplified `state` is accompanied by `internal_state` or equivalent diagnostics distinguishing the phase
- **AND** `finalization_stage` and `failure_stage` distinguish publication blockage from execution or validation failure

**Additional normative rules for this requirement:**

Internal reconciliation or orphan states MAY be exposed directly if documented; if internal states are mapped to a simplified public state model, the API MUST still expose enough diagnostic information (via `internal_state`) for operators to distinguish active execution, finalization, failure, cancellation, and reconciliation in progress.
