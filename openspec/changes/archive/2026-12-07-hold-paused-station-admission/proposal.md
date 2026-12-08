# Proposal

## Why

Pausing a station currently blocks only executor dispatch. Accepted tasks destined for the paused station are still admitted and prepared, so they can fail permanently during input resolution before the pause check is ever reached. This makes pause unsafe as an operator control for holding work: in the EUcent 3.0 incident, 15 MAP-L2 tasks inherited from completed upstream runs failed while MAP-L2 was paused, without creating any runs, because a mandatory scene input was not yet available.

The documented operator intent is already that pause stops admission. The implementation and normative API contract need to enforce that intent so paused work remains durable, visible, and resumable instead of being prepared prematurely.

## What Changes

- **BREAKING**: A paused station no longer admits its accepted, unprepared tasks for run preparation. Those tasks remain in `accepted` with no run, no working root, and no preparation failure while the destination station is paused.
- Upstream finalization may continue to create downstream task records for a paused station; those records are held at admission rather than rejected or discarded.
- Unpausing a station restores normal admission automatically. Held tasks resume on a dispatcher pass without resubmission, using inputs available at actual preparation time.
- Admission excludes paused destinations before applying the bounded candidate-page limit so held work cannot starve admissible work for other stations.
- Existing semantics for already prepared `ready` runs and active `dispatched`/`running` runs are unchanged: pause prevents ready-run dispatch and does not cancel or suspend active execution.
- REST routes, request and response payloads, CLI commands, console controls, executor contracts, and persistence schema remain unchanged. No database migration or new task state is required.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `api`: Change the `Station Pause And Unpause` requirement from allowing admission and preparation while paused to requiring an admission hold, including automatic resumption after unpause.
- `architecture`: Change the `Control-plane background loop cadence` requirement so the dispatcher admission phase excludes paused station destinations before selecting its bounded batch, while retaining batched pause resolution and existing dispatch behavior.

## Impact

- Affected layers: control-plane dispatcher and task-store query behavior, plus the normative REST pause contract. The externally exposed REST, CLI, console, and executor surfaces are unchanged.
- Primary implementation areas: `internal/runs/dispatcher.go`, `internal/store/tasks.go`, and their tests. API and console handlers require no changes because pause state and accepted-task queued counts are already exposed.
- Documentation: align the dispatcher and pause descriptions in `docs/docs/03-concepts.md`, `docs/docs/09-rest-api.md`, and `docs/docs/11-operations.md`; existing CLI text already describes pause as stopping admission.
- Operations: unpausing is sufficient to release held work. Tasks that already failed under the old behavior remain terminal and are not revived by this change.
- Explicitly out of scope: generalized waiting and retry for non-join tasks whose mandatory inputs are temporarily unavailable. Input-readiness barriers and join orchestration for workflows that must wait for several upstream product families remain a separate concern.