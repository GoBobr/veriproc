# Spec Delta

## ADDED Requirements

### Requirement: Publication Retry Independence

Publication retry SHALL be an operation on the producing run's publication records, not a new execution attempt. It MUST reuse the existing `(task_id, retry_index)`, working root, validated artifacts, processing fingerprint, and canonicality. It MUST NOT decrement or alter task execution retry eligibility, and it MUST NOT trigger station execution.

#### Scenario: Repeat publication does not allocate a run
- **GIVEN** a run with validated artifacts
- **WHEN** publication is repeated
- **THEN** no new `(task_id, retry_index)` is allocated and no scheduler job is created

#### Scenario: Execution history remains immutable
- **GIVEN** a failed execution attempt and a later run of the same task
- **WHEN** publication is repeated for either run's validated artifacts
- **THEN** each run's execution failure reason, working root, manifest, and fingerprint remain unchanged

## MODIFIED Requirements

### Requirement: Rolling Archive Entity

The rules in this requirement are normative and SHALL be satisfied by the implementation.

#### Scenario: Publication failure holds finalization
- **GIVEN** a run whose output publication into a rolling archive fails **WHEN** finalization is evaluated **THEN** the run remains in finalization or fails per station policy, and no downstream tasks are created from unpublished data.

#### Scenario: Publication failure fails the run and task
- **GIVEN** a run governed by the publication policy defined by this change whose output publication fails
- **WHEN** finalization is evaluated
- **THEN** the run and task transition to `failed` with publication stage/failure metadata and no downstream tasks are created from unpublished data.

**Additional normative rules for this requirement:**

- **GIVEN** a mandatory input available only through an unavailable archive **WHEN** input resolution runs **THEN** resolution fails and dispatch is prevented.
A rolling archive is a named read-write directory used as operational short-term storage for input selection and optional publication of validated outputs, declared in top-level instance configuration with archive identifier, filesystem path, and retention period; it may carry mode/permissions, publication subdirectory policy, checksum policy, cleanup schedule, and an allowed station list. The archive identifier must be stable within an instance; path and retention are deployment-managed and change only through controlled configuration updates. Paths MUST be visible to backend and compute nodes if used for symlinked input access, and station references such as `rolling:co2m_hot` MUST resolve to a declared archive. Unavailable archives MUST fail input resolution if needed for mandatory inputs. Publication failure after successful job execution MUST transition the run and task to `failed` with queryable publication failure metadata, rather than leaving an apparently active job; it MUST NOT silently create downstream tasks that depend on unpublished data. Only an audited same-run republication may reopen this recoverable failure to finalization; execution and validation failures remain terminal. Repeating publication MUST be an asynchronous enqueue operation that does not create a new run, re-execute the station, alter the producing run's identity, fingerprint, canonicality, or downstream routing history, or require the caller to wait for file movement. Input manifest entries MUST record the archive identifier when an object is selected from a rolling archive, and publication records MUST record target archive, target path, publication mode, and source artifact.
