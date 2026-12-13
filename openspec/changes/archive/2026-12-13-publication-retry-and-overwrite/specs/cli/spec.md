# Spec Delta

## ADDED Requirements

### Requirement: Run Republication Command

`veriproc run republish <task_id>/r<retry_index>` SHALL enqueue publication through the API only, with repeatable `--publication`, `--on-existing`, `--force`/`--reason`, `--yes`, and standard output flags. It MUST NOT access the database/files or wait for file movement. Output SHALL list accepted states and fail on server rejection. Overwrite requires terminal confirmation or `--yes`.

#### Scenario: Republish maps to the API
- **GIVEN** a run with validated publications
- **WHEN** `veriproc run republish <task_id>/r0` executes
- **THEN** it calls only the documented republish endpoint, accepts the `202` response, and renders queued/current per-publication states and run stage

#### Scenario: Overwrite non-interactive confirmation
- **GIVEN** `run republish --on-existing overwrite` with standard input not a terminal and no `--yes`
- **WHEN** invoked
- **THEN** the command refuses with a usage error requiring `--yes` and issues no request

#### Scenario: Accepted publication does not claim completion
- **GIVEN** a large copy publication accepted for asynchronous execution
- **WHEN** output is rendered
- **THEN** the publication is shown as pending/queued rather than `published` and the command exits successfully

#### Scenario: Skip policy is explicit
- **GIVEN** `run republish --on-existing skip`
- **WHEN** the request is accepted
- **THEN** the command sends the explicit policy and later summaries distinguish `skipped_existing` from verified publication

#### Scenario: Server rejection maps to failure exit
- **GIVEN** a republish request rejected because a selected publication is already being attempted
- **WHEN** output is rendered
- **THEN** the conflict is shown and the command exits with a failure status while preserving the server error

#### Scenario: Repeated command is idempotent
- **GIVEN** a successful republish command
- **WHEN** the same command is repeated
- **THEN** no duplicate publication records or downstream tasks are produced

#### Scenario: No validated outputs surfaced
- **GIVEN** a run whose outputs were never validated
- **WHEN** `run republish` is invoked
- **THEN** the server rejection is surfaced with an appropriate failure exit code

#### Scenario: Publication-failed run reopens without execution retry
- **GIVEN** a run and task in `failed` with `failure_stage=publication`
- **WHEN** a valid `run republish` command is accepted
- **THEN** the same run is rendered as `finalizing`/`publication` with queued publications and no new run or scheduler job is created
- **AND** execution retry remains a separate command

### Requirement: Publication Outcome Log

`veriproc logs <task_id>/r<retry_index>` SHALL expose `publication.log` alongside processor logs through the API, without direct working-root access. The log SHALL show each publication's output name, target directory, full target path, mode, result, and failure details where applicable. Output selection/formatting MUST NOT mutate the log.

#### Scenario: Operator retrieves publication log
- **GIVEN** a run with completed publication attempts
- **WHEN** `veriproc logs <task_id>/r0` is invoked
- **THEN** the log artifact list includes `publication.log` with its API-served content
- **AND** the operator can distinguish it from `run_out.log` and `run_err.log`

#### Scenario: Failure output names target and reason
- **GIVEN** a publication that failed under default verification
- **WHEN** the publication log is read
- **THEN** the output name, target directory, mode, failure state, failure stage, and failure reason are present
