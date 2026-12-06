# Tasks

## 1. Paused-destination admission query

- [x] 1.1 Add an opt-in paused-destination exclusion to `store.TaskRepo.List` using a `NOT EXISTS` predicate on `station_controls`, applied before the result limit; preserve existing behavior when the option is unset. Verify with `go test ./internal/store -run TestTaskRepo_ListExcludesPausedDestinations`, including that a station with no control row is treated as unpaused. (architecture: Paused destination is not admitted; Batched pause resolution)
- [x] 1.2 Add a store regression test with more than 100 newer accepted no-run tasks on paused stations and one older eligible task on an unpaused station; verify a limit-100 admission query still returns the eligible task and never returns held tasks. Verify with `go test ./internal/store -run TestTaskRepo_PausedTasksDoNotStarveAdmissionBatch`. (architecture: Paused work does not starve other destinations)

## 2. Dispatcher admission and lifecycle behavior

- [x] 2.1 Wire `admitNewTasks` to the paused-destination filter while leaving `dispatchReady` pause gating intact. Update `TestDispatcher_PausedStationSkipsDispatchUntilUnpaused` so a tick after pause leaves the task `accepted` with no latest run, no failure summary, and no working root; after unpause, verify normal preparation and dispatch resume without resubmission. Verify with `go test ./internal/runs -run TestDispatcher_PausedStationSkipsDispatchUntilUnpaused`. (api: Pause Holds Accepted Tasks Before Preparation; Unpause Releases Held Tasks. architecture: Paused destination is not admitted; Unpause makes held work admissible)
- [x] 2.2 Add a regression test that removes the mandatory input before admission while the destination is paused; verify dispatcher ticks leave the task accepted with no run and no fatal-prepare failure rather than transitioning it to `failed`. Verify with `go test ./internal/runs -run TestDispatcher_PausedStationDoesNotFailMissingInputs`. (api: Pause Holds Accepted Tasks Before Preparation)
- [x] 2.3 Add a downstream-routing regression test using the existing finalization harness: pause the destination before the upstream run completes, verify the created child task and provenance edge remain intact while the child stays accepted with no run across dispatcher ticks, then unpause and verify normal processing resumes. Verify with `go test ./internal/runs -run TestDispatcher_PausedDownstreamTaskHeldUntilUnpause`. (api: Downstream Work Is Held On Paused Destination; Unpause Releases Held Tasks)
- [x] 2.4 Add an active-execution regression test that pauses after dispatch and ticks through the stub executor lifecycle; verify the run continues through polling/finalization to completion and is not cancelled or held by the pause. Verify with `go test ./internal/runs -run TestDispatcher_PauseDoesNotStopActiveRun`. (api: Pause Does Not Stop Active Execution)
- [x] 2.5 Add a dispatcher fairness/cadence test with a full batch of paused work plus one eligible task, and verify the eligible station is admitted in the same pass; also verify a pass containing only paused work reports idle while a later admissible pass reports busy. Verify with `go test ./internal/runs -run 'TestDispatcher_(PausedWorkDoesNotStarveEligibleStation|PausedOnlyWorkIsIdle)'`. (architecture: Paused work does not starve other destinations; Idle backoff; Work found resumes cadence)

## 3. API and queued-visibility regression

- [x] 3.1 Update `TestAPI_Stations_PauseUnpause_AuthAndDispatch` to expect no run after the paused tick, verify station summary reports the held task in `queued_count` with zero run-based failures, then re-fetch the task after unpause and verify a run is created and dispatched. Keep the existing reader/unknown-station authorization assertions and verify with `go test ./internal/httpapi -run TestAPI_Stations_PauseUnpause_AuthAndDispatch`. (api: Pause Holds Accepted Tasks Before Preparation; Unpause Releases Held Tasks; Reader Cannot Pause; Unknown Station Pause)

## 4. Documentation and integrated verification

- [x] 4.1 Update `docs/docs/03-concepts.md`, `docs/docs/09-rest-api.md`, and `docs/docs/11-operations.md` to distinguish the admission hold from the dispatch gate, state that accepted no-run tasks remain queued until unpause, and clarify that already prepared and active runs are not rolled back or cancelled. Verify the rendered wording is consistent and `go test ./...` passes its documentation checks. (api: Station Pause And Unpause; architecture: Control-plane background loop cadence)
- [x] 4.2 Run the final regression and change validation: `go test ./...` and `openspec validate hold-paused-station-admission --strict`; resolve any failures before marking the implementation complete. (all requirements and scenarios in this change)

## Workflow follow-up

- Archive `hold-paused-station-admission` through the OpenSpec archive workflow after implementation review, syncing the `api` and `architecture` deltas into the main specs.