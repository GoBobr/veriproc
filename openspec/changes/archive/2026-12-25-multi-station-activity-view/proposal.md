# Proposal

## Why

Operators investigating pipeline activity currently open each station activity page in a separate browser tab and can only inspect one station at a time. This fragments triage when a problem spans several stations, and the station label's new-tab behavior interrupts the dashboard workflow. The station activity view should stay in the current tab and support filtering runs across any selection of the instance's stations, including an explicit all-stations view.

## What Changes

- Opening a station from the dashboard station label navigates to the station activity page in the same browser tab (hash route) instead of a new tab; task detail links keep their existing new-tab behavior.
- Add a read-only **Station view** anchor in each dashboard instance card header (next to the health indicator) that opens that instance's station activity page with all stations selected, without embedding the station filter link in the since/completed control row. The station route accepts a pathless instance-level form whose default selection is all stations; legacy single-station paths still select that station.
- The station activity page gains a station filter shown inline in the page title as a dropdown trigger. Its collapsed label summarizes the selection: a single station id, selected ids joined with ` + ` (truncated with `+N more`), `all stations`, or `no stations`.
- The filter dropdown lists all instance stations with checkboxes, per-station paused markers, and explicit **Select all** / **Unselect all** actions. Selection states are literal: all stations selected means all-station runs; no stations selected means an empty state with no runs query; checking one station from none starts a subset.
- Selection is encoded in the URL hash so refresh, back/forward, and linking work; legacy single-station URLs remain valid.
- Per-station header controls (Pause/Resume, Config) are disabled and the paused badge is hidden unless the effective selection resolves to exactly one station. Run selection mode and per-run batch actions continue to work across a multi-station result set.
- No separate Station column is added; station identity remains encoded in the task/run identifier prefix. Task-only rows are shown across selected stations and use their destination station's paused state when known.
- Add a console gateway station-list endpoint (`GET /api/console/instances/{instance_id}/stations`) and a multi-station run-list endpoint (`GET /api/console/instances/{instance_id}/runs`) accepting repeated `station_id` query parameters; the existing path-scoped station runs endpoint remains supported for compatibility.
- Extend the upstream REST API `GET /api/v1/runs` and `GET /api/v1/tasks` station filter to accept repeated `station_id` values so multi-station subsets keep server-side sorting, cursor pagination, and task-only enrichment correct.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `console`: change station-label navigation to same-window, add the instance-card Station view entry point and pathless all-stations route, add the station selector/title summary and all/none/subset selection semantics to the station activity view, disable per-station controls outside single-station selection, extend the gateway API surface with station-list and multi-station run endpoints, and preserve task-only activity across selected stations.
- `api`: allow repeated `station_id` filters on the run-list and task-list operations for multi-station queries while keeping single-value behavior backward compatible.

## Impact

- **Affected layers:** operator console frontend, console gateway, upstream daemon REST API (`internal/store`, `internal/httpapi`). No CLI or executor behavior changes.
- **REST API:** additive repeated `station_id` filter support on `/api/v1/runs` and `/api/v1/tasks`; new console endpoints `/api/console/instances/{instance_id}/stations` and `/api/console/instances/{instance_id}/runs`; existing station-scoped routes stay valid.
- **Console:** `webapp/src` routing, station activity page, instance card header, station row navigation, API client/types/styles; `internal/console` handlers, upstream calls, and tests.
- **Documentation:** update `docs/docs/10-web-console.md` (instance card Station view link, station activity view, and endpoint list) and `docs/docs/09-rest-api.md` (repeated station filters).
- **Verification:** Go store/API/console tests and focused webapp tests covering navigation, filter states, URL encoding, control disabling, multi-station pagination/sorting, and task-only activity.
- **Compatibility:** single `station_id` requests and legacy station activity links keep working; no persistence migration is required.
