# Spec Delta

## MODIFIED Requirements

### Requirement: Station Pause And Unpause

Pause and unpause operations MUST validate that the station exists, persist the new paused state, and return the resulting station status.
A paused station MUST NOT begin preparing accepted tasks that have no run and MUST NOT dispatch ready runs. Tasks held at admission MUST remain accepted, retain queued visibility, and become eligible for preparation when the station is unpaused without requiring resubmission. Pause MUST NOT cancel or suspend active runs.

#### Scenario: Pause Persists And Blocks Dispatch
- **GIVEN** a station with ready runs
- **WHEN** pause is called and persisted
- **THEN** ready runs for that station are not dispatched

#### Scenario: Pause Holds Accepted Tasks Before Preparation
- **GIVEN** a paused station and an accepted task for that station with no run
- **WHEN** dispatcher admission runs
- **THEN** the task remains accepted with no run and no working root
- **AND** the task is not failed due to input resolution or preparation
- **AND** the task remains visible as queued station work

#### Scenario: Downstream Work Is Held On Paused Destination
- **GIVEN** a paused destination station and an upstream run that routes work to it
- **WHEN** downstream task creation occurs
- **THEN** the downstream task and its provenance are recorded
- **AND** the downstream task remains accepted with no run until the destination is unpaused

#### Scenario: Unpause Releases Held Tasks
- **GIVEN** a paused station with accepted tasks held before preparation
- **WHEN** unpause is called and dispatcher admission runs
- **THEN** the held tasks become eligible for normal preparation and dispatch
- **AND** clients do not need to resubmit them

#### Scenario: Pause Does Not Stop Active Execution
- **GIVEN** dispatched or running runs for a station
- **WHEN** pause is called and persisted
- **THEN** those runs are not cancelled or suspended as a result of the pause
- **AND** polling and finalization continue normally

#### Scenario: Reader Cannot Pause
- **GIVEN** API authentication enabled and a reader-scoped credential
- **WHEN** the reader calls pause or unpause
- **THEN** the request is rejected as unauthorized

#### Scenario: Unknown Station Pause
- **GIVEN** a pause request for a nonexistent station
- **WHEN** the operation is attempted
- **THEN** it is rejected because the station does not exist

**Additional normative rules for this requirement:**

Mutating station operations REQUIRE operator authorization when API authentication is enabled; reader credentials may use list and summary endpoints but MUST NOT pause or unpause stations.