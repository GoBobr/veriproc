# Spec Delta

## MODIFIED Requirements

### Requirement: Control-plane background loop cadence

The dispatcher loop MUST admit eligible unprepared accepted tasks, dispatch ready runs, poll active runs, and finalize runs whose jobs reach a terminal state. Admission MUST skip tasks whose destination station is paused; held tasks MUST remain accepted and become eligible after unpause without starving work for other stations. Adaptive cadence MUST back off when no work is found and MUST resume base cadence when work is found. Pause state MUST be resolved in batch per pass rather than per task or per run.

#### Scenario: Idle backoff
- **GIVEN** a dispatcher pass that finds no work
- **WHEN** the next tick is scheduled
- **THEN** the tick interval backs off from the base cadence while remaining bounded

#### Scenario: Work found resumes cadence
- **GIVEN** a dispatcher in backed-off cadence
- **WHEN** a subsequent pass finds admissible work
- **THEN** the tick interval returns to the base cadence immediately

#### Scenario: Paused destination is not admitted
- **GIVEN** an accepted task with no run whose destination station is paused
- **WHEN** a dispatcher admission pass observes the pause
- **THEN** the task is not prepared and remains accepted with no run
- **AND** no working root or preparation failure is created for it

#### Scenario: Paused work does not starve other destinations
- **GIVEN** enough accepted tasks on paused stations to fill an admission batch
- **AND** an accepted task on an unpaused station that is eligible for admission
- **WHEN** a dispatcher admission pass executes
- **THEN** the eligible task on the unpaused station is admitted in that pass

#### Scenario: Unpause makes held work admissible
- **GIVEN** accepted tasks that were skipped because their destination station was paused
- **WHEN** the station is unpaused and a dispatcher admission pass executes
- **THEN** those tasks are eligible for normal preparation without resubmission

#### Scenario: Batched pause resolution
- **GIVEN** multiple stations with pending pause state
- **WHEN** a dispatcher pass executes
- **THEN** pause state is resolved in batch, not once per task or run