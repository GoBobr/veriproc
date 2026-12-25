# Design

## Context

See `proposal.md` for motivation and `specs/console/spec.md` / `specs/api/spec.md` for the behavior contract. The console is a hash-routed Preact SPA behind a Go gateway. Dashboard station labels currently open a station activity page in a new tab, and the gateway exposes only a path-scoped single-station runs endpoint. Upstream `GET /api/v1/runs` and `GET /api/v1/tasks` filter by a single `station_id`; the store filters use one station predicate. The upstream station listing (`GET /api/v1/stations`) and its client method already exist but are not routed through the console gateway.

## Goals / Non-Goals

**Goals:**

- Make station navigation stay in the current tab while preserving task-detail new-tab behavior.
- Provide a direct per-instance station-view entry point from the dashboard card to the all-stations view.
- Provide an explicit, collision-free station selection state model (none, subset, all) with correct server-side sorting and cursor pagination across stations.
- Reuse existing per-run actions and selection identity so batch operations need no station-scoped API changes.
- Keep single-station endpoints and legacy links backward compatible.

**Non-Goals:**

- Adding a station column, per-run station disambiguation, or parsing station IDs from task IDs for display.
- Adding a global top-bar station-view link or an instance chooser outside the dashboard cards.
- Changing task-detail navigation, dashboard visibility/hide semantics, run actions, publication, or delete behavior.
- Adding station-scoped bulk actions (for example pausing multiple stations at once).
- Supporting retired stations in the station filter list or adding a free-text station search.

## Decisions

### Same-window station navigation

Render the dashboard station label as an anchor to the existing hash route instead of calling `window.open`. Default activation navigates in the same tab; browser modifier clicks can still open a new tab. Keep task-detail links and status buttons opening a new tab. Update the station row tests to assert the link target rather than `window.open`.

### Instance card Station view link and pathless route

Add a read-only Station view anchor in each instance card's header row, right-aligned next to the health indicator. The link targets `#/instances/{instanceID}/stations?mode=all`, so it lands on the all-stations view. Place it in the header rather than the preset/completed row: the preset row controls the dashboard's since/completed interval, while station activity is paged run history independent of that interval, and the header keeps the navigation affordance separate from the wrapping filter controls. A global top-bar link is rejected because it would need an instance chooser or would pick an arbitrary instance.

Update the hash router and App station-page rendering so the station path segment is optional. A pathless instance-level route with no selection parameters defaults to all configured stations; an explicit all-stations mode does the same. The legacy path form continues to select the single path station, and the dashboard station label keeps linking to that single-station form. The link remains available to viewer and anonymous read-only sessions; the station activity page surfaces its own access or upstream errors.

### Station selection model and URL encoding

Represent selection in the hash query so refresh, back/forward, and sharing work. Use a separate `mode` parameter for the two non-list states and repeated `stations` parameters for a subset: `mode=all` for all stations, `mode=none` for no stations, and repeated `stations=<id>` for a subset. With a station path, absent selection parameters preserve legacy behavior by selecting that path station; a pathless instance-level route with absent selection parameters defaults to all configured stations. A dedicated `mode` key avoids collisions with a configured station literally named `all` or `none`. Selection changes reset the run cursor stack and selected-run set, matching existing page-size/sort reset behavior.

Canonicalize a subset that equals every configured station to `mode=all`, so a later station-list refresh is followed consistently. Resolve `mode=all` to the explicit list of configured station IDs when requesting runs; this makes the table match the checkboxes exactly and excludes historical runs of stations that are no longer configured. From `mode=none`, checking one station creates a subset of that station rather than implicitly adding it to all stations.

### Title-inline filter control

Show the filter as a button inside the page title row after `instanceID /`: single id, selected ids joined with ` + ` and truncated with `+N more`, `all stations`, or `no stations`. The button carries the chevron and accessible expanded/menu state; the dropdown keeps its menu open while checkboxes are toggled and closes on outside click or Escape. Keep **Select all** and **Unselect all** as explicit actions at the top of the dropdown, followed by a divider and the station checkbox list with paused markers. The title row already wraps, so long summaries can ellipsize with a full tooltip.

Alternative considered: a separate Stations button next to the title row. It avoids making the title interactive but consumes scarce header width; the title-integrated trigger keeps the selection where the page context is shown.

### Station-scoped controls

Define the effective station set from the selection state. Enable Pause/Resume, Config, and the paused badge only when the effective set has exactly one station (a single selection, or all-stations when the instance has one station). Otherwise gray out Pause/Resume and Config with a single-station tooltip and hide the paused badge. Pause/Resume uses a neutral disabled label in multi mode because its resume/pause label depends on one station's state. Config opens for the effective single station ID, not necessarily the original path station. Run select mode and batch actions remain available because selection/action identity is per task and retry index, unique across stations.

### Station list and runs endpoints

Add `GET /api/console/instances/{instance_id}/stations` proxying the upstream station listing (`station_id`, `station_name`, `paused`). The frontend fetches it independently of the run page (periodically or when opening the filter) so the filter list and paused markers stay current.

Add `GET /api/console/instances/{instance_id}/runs` accepting one or more repeated `station_id` query parameters, plus the existing pagination, sorting, and state parameters. Reject requests with no `station_id` as invalid so a missing filter cannot accidentally become an all-runs query. Keep the path-scoped station runs endpoint as a compatibility wrapper around the same logic. Share upstream query building, task-only enrichment, and paused-state population between both handlers.

Preserve `paused` only for single-station responses; multi-station paused information comes from the station list. Extend the task-only collection entries with destination `station_id` when upstream provides it so multi-station rows can explain paused admission using the per-station paused map without adding a visible column.

Alternative considered: the frontend calls the single-station endpoint once per selected station and merges pages client-side. Rejected because global sorting and cursor pagination would only cover locally fetched pages, polling cost scales with station count, and task-only merging would be inconsistent. Alternative considered: omit the station filter for all stations. Rejected for the explicit list so the result matches the checked stations and does not surface runs for unlisted retired stations.

### Upstream multi-station filtering

Extend `GET /api/v1/runs` and `GET /api/v1/tasks` to read repeated `station_id` query values. Keep single-value handling identical by treating a one-element list as the existing filter. Add slice fields to the run and task list filters and emit an `IN` predicate over the station-revision join (runs) or destination station column (tasks). Cursor pagination, ordering, state filters, and task-only preparation stay unchanged and operate on the combined result.

Alternative considered: adding a new `station_ids` comma-separated parameter. Rejected because it duplicates the existing parameter, needs a new separator-escaping contract, and repeated query parameters are the natural HTTP idiom and work with `url.Values`.

### Frontend data flow for the selected station set

When the selection resolves to no stations, skip the runs query, render the empty-state prompt, hide pagination, and show no task-only sections. When it resolves to one or more stations, issue one runs request per poll with the resolved station IDs. Derive the title summary and control state from the selection and loaded station list. While the station list is loading, keep the legacy path station as the effective selection for display so the initial render does not flash `no stations`.

On first open, default the station table to `created_at` descending so the newest runs are visible immediately. Keep the API endpoint's omitted-`sort` default unchanged (`run_id`) for compatibility, while the frontend always sends its current sort column and direction explicitly. The Status column continues to sort by `run_id`.

For task-only queued rows in multi-station mode, look up the row's destination station in the station list to decide whether to show the paused-admission explanation; fall back to the generic accepted/waiting text when the station or its paused state is unknown. Single-station behavior keeps using the runs response's `paused` field.

## Risks / Trade-offs

- **Many selected stations make the runs request URL and hash long** → Only station identifiers are repeated (no payloads), typical instances have few stations; if URL-length problems appear, the station list endpoint can later resolve a compact all/sentinel form server-side.
- **Station list and run response can be briefly inconsistent** → Treat the station list as authoritative for filter membership and paused markers; refresh it alongside runs and fall back gracefully when a station is unknown.
- **Retired stations' historical runs are omitted from all-stations view** → This matches the checkbox set and avoids unlabeled rows; all-stations means every configured station, which is the documented behavior. Single-station links for retired stations remain reachable if the path station is unknown but its runs exist.
- **A station named like a sentinel** → Avoided by using a separate `mode` parameter rather than reserving values in the station list.
- **Task-only activity is bounded by the existing upstream task-list limit** → Keep the existing best-effort bounded behavior; an all-stations task-only list may truncate at the same limit as today per station but does not affect run pagination or correctness.
- **Disabled Pause/Resume label ambiguity in multi mode** → Use a neutral disabled label plus tooltip and restore the state-dependent label as soon as exactly one station is selected.
- **Stale station selection after a station disappears from the list** → All-stations mode resolves to the current configured station list; explicit subset IDs are preserved so shared and legacy links still load runs for stations that are no longer configured, while the summary falls back to the raw station ID when no display entry exists.

## Migration Plan

No database migration or configuration change is required. The upstream API change is additive and backward compatible (repeated `station_id` plus unchanged single-value behavior). The console endpoints are additive; the existing station runs path remains supported. Deploy the upstream daemon and console gateway together for multi-station filtering, then the frontend bundle. Rollback restores the prior frontend and gateway; existing station routes continue to work throughout.
