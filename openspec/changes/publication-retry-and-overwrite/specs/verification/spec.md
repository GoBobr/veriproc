# Spec Delta

## ADDED Requirements

### Requirement: Publication Retry And Overwrite Invariants

The test suite SHALL verify publication as a durable, asynchronous, retryable stage independent of station execution. Tests MUST cover intent-before-effect recovery, identity-based postconditions without checksum generation or full-content reads, atomic overwrite, non-blocking finalization, worker store independence, publication-blocked resume, no duplicate downstream effects, run-scoped republication, per-record archive resolution, and downstream-input overwrite protection.

#### Scenario: Crash between target write and record completion
- **GIVEN** a persisted publication intent and the staging target identity recorded before rename
- **WHEN** the renamed target exists after a simulated crash before the terminal record update
- **THEN** retry matches the recorded identity and marks the same publication `published` without checksum computation or duplication

#### Scenario: Stale target is not reported published
- **GIVEN** an existing archive target with a different size
- **WHEN** publication runs under default policy and a run-scoped republish is attempted without overwrite
- **THEN** the publication is failed/conflicted, the target is unchanged, the run is publication-blocked, and no dependent downstream task exists

#### Scenario: Same-size unverified target is not reported published
- **GIVEN** an existing same-size regular-file target with different or unknown bytes and no shared or recorded filesystem identity
- **WHEN** publication runs under default policy
- **THEN** verification returns `unverified` without a checksum or full-content comparison, the target is unchanged, and the run is publication-blocked

#### Scenario: Overwrite repairs stale target
- **GIVEN** the same stale or unverified target and an explicit overwrite request
- **WHEN** publication runs
- **THEN** the target is replaced from the validated source without a full-content pre-comparison, the replacement is recorded, and previously existing downstream input references are guarded

#### Scenario: Skip preserves an existing target
- **GIVEN** an existing archive target and an explicit `on_existing: skip` request
- **WHEN** publication runs
- **THEN** the target remains unchanged, the publication succeeds with `skipped_existing`, and no content comparison occurs

#### Scenario: Skip publishes an absent target
- **GIVEN** no archive target and an explicit `on_existing: skip` request
- **WHEN** publication runs
- **THEN** the target is created and verified normally

#### Scenario: Republish complete run is side-effect bounded
- **GIVEN** a completed run
- **WHEN** an authorized caller's overwrite republication is accepted and executed
- **THEN** only publication records/targets change; no new run, task, job, retry index, fingerprint, canonicality election, or downstream routing record is created

#### Scenario: Publication retry resumes finalization once
- **GIVEN** a publication-blocked run
- **WHEN** the same republication request is accepted twice and the worker completes the required publications
- **THEN** the run completes and downstream tasks are created exactly once

#### Scenario: Async publisher uses record archive
- **GIVEN** pending publication assignments for two different archive identifiers
- **WHEN** the asynchronous publisher processes them
- **THEN** each object is written under its own archive root

#### Scenario: Finalization does not execute publication
- **GIVEN** a validated large output requiring copy publication
- **WHEN** finalization runs
- **THEN** only durable intents are committed, no archive bytes are copied by the finalizer, and other dispatcher work remains runnable

#### Scenario: Worker has no store access
- **GIVEN** an assignment and a publication worker
- **WHEN** the worker executes and returns an outcome
- **THEN** the control plane alone persists the attempt, publication, and run-stage changes

#### Scenario: Publication verification avoids content reads
- **GIVEN** multi-gigabyte source and target files
- **WHEN** publication verifies postconditions
- **THEN** it uses stat/identity metadata only and neither computes a checksum nor reads file contents solely for comparison

#### Scenario: Downstream input overwrite is guarded
- **GIVEN** a target already selected as a downstream run input
- **WHEN** overwrite is attempted without force and then with an audited force
- **THEN** the default attempt leaves bytes unchanged and the forced attempt records actor, reason, and affected downstream references
