# Tasks

## 1. Upstream multi-station filters

- [x] 1.1 Extend run and task store list filters with multi-station slice fields and SQL `IN` predicates while preserving the single `StationID` / `DestinationStationID` behavior; verify store tests cover Requirement: List Or Query Runs, Scenario: Filter Runs By Multiple Stations and Requirement: List Or Query Tasks, Scenario: Filter By Multiple Stations, plus existing single-station, task-filter, state-filter, and deterministic-ordering tests.
- [x] 1.2 Parse repeated `station_id` query values in `GET /api/v1/runs` and `GET /api/v1/tasks` handlers and pass them to the store filters; verify HTTP API tests cover Requirement: List Or Query Runs, Scenarios: Filter Runs By Multiple Stations, Filter Runs By Task, and Executor Type In Summary, and Requirement: List Or Query Tasks, Scenarios: Filter By Station And State, Filter By Multiple Stations, and Deterministic Ordering, including unchanged single-`station_id` behavior.
- [x] 1.3 Document repeated `station_id` filtering for runs and tasks in `docs/docs/09-rest-api.md` and verify `go test ./docs/...` passes.

## 2. Console gateway endpoints

- [x] 2.1 Add `GET /api/console/instances/{instance_id}/stations` proxying the upstream station listing (`station_id`, `station_name`, `paused`) and wire the gateway route and client; verify console handler/router tests cover Requirement: Station Activity Table, Scenario: Station runs endpoint (station-list behavior) and Requirement: Gateway Minimum API Surface endpoint inventory.
- [x] 2.2 Add `GET /api/console/instances/{instance_id}/runs` accepting one or more repeated `station_id` values, rejecting requests without any `station_id` as invalid, sharing query/task-only/paused population with the legacy path-scoped station runs endpoint; verify handler tests cover Requirement: Station Activity Table, Scenario: Station runs endpoint, Requirement: Gateway Minimum API Surface, and Requirement: Unprepared Tasks In Station Activity, Scenario: Run pagination remains independent.
- [x] 2.3 Populate `station_id` on task-only collection entries when upstream provides it and return `paused` only for single-station queries; verify console handler tests cover Requirement: Station Activity Table, Scenario: Station runs endpoint task-only and paused rules, and Requirement: Unprepared Tasks In Station Activity, Scenario: Multi-station task-only activity (response contract).
- [x] 2.4 Document the station-list and multi-station runs endpoints and their query/error semantics in `docs/docs/10-web-console.md` and verify `go test ./docs/...` passes.

## 3. Frontend navigation and station filter

- [x] 3.1 Render the dashboard station label as an anchor to the station activity hash route instead of `window.open`; update station-row tests and verify Requirement: Station Activity Table, Scenario: Same-window station navigation and existing per-row context-menu behavior tests.
- [x] 3.2 Extend hash routing to parse station-selection query state (`mode=all`, `mode=none`, repeated `stations` values, legacy single-station default) and to accept a pathless instance-level station route defaulting to all stations, render the station page without a station path segment, add console client methods for the station list and multi-station runs queries, and extend task-only types; verify router/client tests cover Requirement: Station Activity Table, Scenarios: Station selection in the URL and Station runs endpoint (frontend request contract).
- [x] 3.3 Implement the title-inline station filter trigger summary and dropdown with station checkboxes, paused markers, and explicit Select all / Unselect all actions, including none/subset/all resolution, all-list run requests, none empty-state without a runs request, cursor/selection reset, and page/task-only rendering without a station column; verify webapp tests cover Requirement: Station Activity Table, Scenarios: Table columns, Select mode, Sorting and pagination, Station filter summary and dropdown, and Explicit select all and unselect all.
- [x] 3.4 Enable Pause/Resume, Config, and the paused badge only when the effective selection resolves to one station, disable Pause/Resume and Config with a single-station explanation otherwise, hide the paused badge in multi/none states, and target Config at the effective single station; verify webapp tests cover Requirement: Station Activity Table, Scenario: Per-station controls in multi-station selection.
- [x] 3.5 Update task-only sections for multi-station/all selection to show records across selected stations and derive the paused-admission explanation from the destination station's paused state, while suppressing them in the no-stations state; verify webapp tests cover Requirement: Unprepared Tasks In Station Activity, Scenarios: Held accepted task appears while paused, Preparation failure appears with its reason, Empty runs with task activity do not produce empty state, Run pagination remains independent, and Multi-station task-only activity.
- [x] 3.6 Add a read-only Station view anchor to the instance card header next to the health indicator that opens `#/instances/{instanceID}/stations?mode=all` in the same tab for viewers and anonymous sessions; verify webapp tests cover Requirement: Multi-Instance Dashboard Grid, Scenarios: Instance block contents and Instance card opens all-station station view.
- [x] 3.7 Update `docs/docs/10-web-console.md` for the instance card Station view link, same-window station navigation, pathless/all-stations station URL forms, the station filter states/title summary, Select all/Unselect all semantics, disabled per-station controls, no station column, and task-only behavior; verify `go test ./docs/...` passes.

## 4. Integration verification

- [x] 4.1 Run focused and broad verification: `go test ./internal/store/... ./internal/httpapi/... ./internal/console/...`, `go test ./docs/...`, `npm test` and `npm run build` in `webapp/`, and `openspec validate --strict multi-station-activity-view`; fix regressions and confirm existing dashboard/station/task behavior remains intact.

## Workflow follow-up

- Archive the change after review and implementation are complete.
