# 10. Operator Web Console

The operator console is a **separate gateway process** (`veriproc-console`) that polls one
or more upstream `veriprocd` instances and serves a browser UI. It is independent of any
single daemon: one console can front several deployments.

```mermaid
flowchart LR
  B["Browser"] --> G["veriproc-console gateway<br/>(serves webapp/dist + /api/console)"]
  G --> D1["veriprocd #1"]
  G --> D2["veriprocd #2"]
  G --> CDB[("console SQLite")]
```

## 10.1 What it provides

- A dashboard aggregating tasks, runs, and station health across configured instances.
- Per-instance interval filters (`since` presets plus a custom date-time picker) and a
  "completed" toggle that shows every job finished inside the selected interval
  regardless of the completed-visibility timeout.
- Browsing of run trees and file previews within allow-listed filesystem roots.
- Its own authentication (`viewer`/`operator` tokens), independent of upstream daemons.
- A small SQLite database for console tokens, audit, and UI state.

## 10.2 Running it

Build the frontend first (see [Installation §4.3](04-installation-build.md)), then:

```bash
./bin/veriproc-console --config sandbox-console/console.yaml
# open http://127.0.0.1:8090/ and sign in with a configured token
```

### Flags

| Flag | Env | Default | Meaning |
|------|-----|---------|---------|
| `--config <path>` | `VERIPROC_CONSOLE_CONFIG` | — (required) | Console YAML config. |
| `--http-addr <addr>` | — | from config | Override `http.bind_addr`. |
| `--webapp-dir <path>` | `VERIPROC_CONSOLE_WEBAPP` | from config | Override the built-frontend directory. |
| `--log-level <level>` | — | `info` | trace\|debug\|info\|warn\|error. |

## 10.3 Configuration

```yaml
schema_version: veriproc.console/v1

http:
  bind_addr: 127.0.0.1:8090

ui:
  refresh_interval: 5s            # dashboard auto-refresh cadence
  visible_slot_count: 15          # number of live slots shown
  task_order: status_grouped      # status_grouped (default) | task_id | created_at
  completed_visibility_timeout: 30s   # how long completed items linger
  default_stats_since: 24h        # default stats window
  upstream_summary_timeout: 30s   # timeout fetching an instance summary
  preview_max_bytes: 1048576      # max bytes served by file preview
  station_runs_page_size: 50      # default page size for station activity view
  page_title: VeriProc Operator Console  # top-bar heading and browser tab title

db:
  dsn: file:sandbox-console/console.db   # console-scoped SQLite (schema auto-created)

auth:
  # Preferred: authenticate against the same access profile the daemons use.
  # When profile_path is set it is the sole credential source; the inline
  # tokens below no longer authenticate anyone.
  profile_path: /shared/veriproc/access.profile
  # Admit credential-less reads of /api/console/* as a read-only session so
  # the dashboard opens without a login. Independent of each daemon's own
  # allow_unauthenticated_readers flag.
  allow_anonymous_browsing: true
  # Legacy (only when profile_path is unset): console-local identities.
  # Plaintext only for local use. The gateway stores SHA-256 hashes at
  # registration time; plaintext is never persisted.
  tokens:
    - { subject: viewer-demo,   role: viewer,   token: sandbox-viewer-token }
    - { subject: operator-demo, role: operator, token: sandbox-operator-token }

webapp_dir: webapp/dist            # built Preact bundle

instances:
  - id: sandbox1
    title: Sandbox1
    base_url: http://127.0.0.1:8080      # upstream veriprocd
    token: ""                            # bearer token for upstream (if it requires auth)
    upstream_timeout_ms: 10000
    working_root_base: sandbox1/data/working-roots
    allowed_roots:                       # filesystem containment for browsing/preview
      - sandbox1/data/working-roots
      - sandbox1/rolling-archives
```

### Config reference

| Section | Key | Meaning |
|---------|-----|---------|
| `http` | `bind_addr` | Address the console UI/API listens on. |
| `ui` | `refresh_interval` | How often the dashboard refreshes. |
| `ui` | `visible_slot_count` | Number of live processing slots displayed. |
| `ui` | `task_order` | Console-wide task ordering: `status_grouped` (default), `task_id`, or `created_at`. See [Task ordering](#task-ordering). |
| `ui` | `completed_visibility_timeout` | How long completed items stay visible. `0` disables age-based pruning: completed jobs then always remain in the rows and the dashboard "completed" toggle is disabled. |
| `ui` | `default_stats_since` | Default statistics lookback window. |
| `ui` | `upstream_summary_timeout` | Per-instance summary fetch timeout. |
| `ui` | `preview_max_bytes` | Maximum file-preview size. |
| `ui` | `station_runs_page_size` | Default page size for the station activity view's run table (default: 50). |
| `ui` | `page_title` | Console top-bar heading and browser tab title (default: `VeriProc Operator Console`). |
| `db` | `dsn` | Console SQLite location (`file:<path>`). |
| `auth.profile_path` | — | Shared access-profile file; when set it replaces `auth.tokens` as the credential source. |
| `auth.allow_anonymous_browsing` | — | Admit credential-less reads of the console API as a read-only session. Independent of the daemons' `allow_unauthenticated_readers`. |
| `auth.tokens[]` | `subject` / `role` / `token` | Legacy console-local identities (used only when `profile_path` is unset). Roles: `viewer`, `operator`. |
| `webapp_dir` | — | Directory of the built frontend bundle. |
| `instances[]` | `id` / `title` | Instance identity and display name. |
| `instances[]` | `base_url` | Upstream `veriprocd` URL. |
| `instances[]` | `token` | Bearer token used to call the upstream (if it requires auth). |
| `instances[]` | `upstream_timeout_ms` | Per-request timeout to the upstream. |
| `instances[]` | `working_root_base` | Base path for resolving run working roots in the UI. |
| `instances[]` | `allowed_roots` | Filesystem roots that may be browsed/previewed; resolved to absolute, symlink-checked paths at startup. |

### Task ordering

`ui.task_order` is a console-wide setting applied to every managed instance;
there is no per-instance or per-station override. It accepts:

- **`status_grouped` (default)** — current/actionable work first: running,
  queued/accepted (including accepted task-only occupants), failed/cancelled,
  then completed history, with task ID descending inside each group.
- **`task_id`** — all visible task occupants by task ID ascending, regardless
  of status. A task keeps its position when its status changes.
- **`created_at`** — all visible task occupants by the owning task's creation
  time, newest first. Equal timestamps use task ID ascending. A retry uses the
  original task's timestamp, not the newer run's creation time, so retries do
  not move the task. If an older upstream omits a task timestamp, that
  occupant sorts after all timestamped occupants by task ID; run creation,
  terminal, and window times are never substituted.

All modes share the same visibility rules: hidden acknowledgements, completed
visibility/interval handling, latest-run-per-task deduplication, and
post-ordering truncation with task-only occupant handling are identical. Empty
slots follow all non-empty occupants, and the overflow badge continues to
count visible task occupants beyond the configured slot count.

**Dashboard layout.** Instance cards are aligned to the left edge of their grid
tracks with a 10px outer gutter and 10px spacing between cards; each card keeps
its configured maximum width and never centers itself in an unused track.

Each instance card header carries a read-only **Station view →** link next to the
health indicator. It opens that instance's station activity page in the same tab
with all stations selected (`#/instances/{instance_id}/stations?mode=all`). The
link is available to viewer and anonymous read-only sessions.

## 10.4 Security notes

- **Shared access profile:** with `auth.profile_path` set, the gateway verifies console
  logins against the same file the daemons read, so a token resolves to the same subject
  everywhere (`reader` → console `viewer`, `operator` → console `operator`). The
  console-local `api_tokens` table is *not* an authority once a profile is configured.
- **Credentials come from the `Authorization` header only.** The former
  `?access_token=` query parameter is no longer accepted (query credentials leak into
  logs and browser history).
- **No user management in the console.** The gateway serves no endpoint that lists, adds,
  modifies, or revokes access-profile entries, and no console mutating endpoint writes the
  profile file. Grant and revoke access with the CLI (`veriproc users`, see
  [CLI §8.11](08-cli.md#811-users-access-profile-management)).
- **Anonymous browsing** (`auth.allow_anonymous_browsing`) opens the dashboard as a
  read-only session; mutating endpoints still require a credential. This flag is
  independent of each daemon's `allow_unauthenticated_readers`: upstream reads are relayed
  with a credential chosen per call (see *Upstream credential relay* below), so the daemon's
  flag still governs anonymous content reads through the console exactly as it governs
  direct API access.
- **A rejected credential is never a silent guest.** The console distinguishes two
  surfaces:
  - **Content endpoints** (`/api/console/instances`, dashboards, run trees, …) treat a
    credential that matches no profile entry like no credential at all: with anonymous
    browsing enabled the read is served as a read-only guest and the response carries
    `X-VeriProc-Auth: credential-rejected`. A mutating endpoint rejects it outright.
  - **The identity endpoint** (`GET /api/console/identity`) is the login path, and it is
    strict: an unmatched credential is rejected with `401` and a message stating that no
    access-profile entry matches. The sign-in dialog therefore shows the failure, and the
    dialog can be closed — the console keeps working in whatever session state it already
    had. A wrong password is never silently swapped for a guest session.
- **Instance visibility:** the gateway probes each instance's health and hides instances
  that are unreachable or whose probe fails, so the list only shows instances the console
  can talk to. The set is re-probed after a successful login. A credential rejection on an
  instance's *content* does not hide it — the pane shows a permission notice instead (see
  *Access-denied panes* below).
- **Token storage:** the gateway hashes tokens (SHA-256) at registration; plaintext from
  the config is never written to the database. Still, treat the config file as a secret and
  replace sandbox tokens for any non-local deployment.
- **Filesystem containment:** only paths under `allowed_roots` can be reached through the
  run-tree and file-preview endpoints. Symlinks are resolved and checked, so a symlink
  cannot escape the allow-list. Keep `allowed_roots` as narrow as possible.
- **Upstream credential relay:** every gateway→daemon request presents a bearer token
  chosen per call:
  - **Authenticated console caller** → the caller's own credential is relayed upstream, so
    the daemon sees the logged-in user's profile entry (a `viewer` session relays a `reader`
    credential, an `operator` session an `operator` one).
  - **Anonymous caller** (including a rejected credential downgraded to guest) → the
    configured per-instance service credential (`instances[].token` / `token_env` /
    `token_file`) is used; if none is configured, no `Authorization` header is sent.

  Consequence: with no service credential configured, anonymous visitors see the
  access-denied pane on every instance, but signing in with a valid profile token makes the
  panes load — the daemon then accepts the relayed credential. Operator-only upstream
  actions (submit/pause/cancel) are limited by the *relayed* credential, so a `viewer`
  console session cannot perform them even when `instances[].token` is an operator token.
- **Access-denied panes:** when an instance's content fetch is rejected upstream (`401`/
  `403`), the dashboard response carries `status: "access_denied"` with an empty station
  array, and the web console renders a permission notice in that instance's pane — stating
  that the current session lacks permission — instead of failing to render or showing a raw
  upstream error blob. The pane carries no login button of its own; signing in happens from
  the top bar. Other upstream failures still render as `status: "degraded"` with the error
  text.

## 10.5 Console API surface

The gateway serves the static bundle plus a console API (e.g. dashboard aggregation,
instance listing, and per-instance proxy endpoints) under `/api/console`. The browser app
consumes these; you normally do not call them directly. Upstream calls honor each
instance's `upstream_timeout_ms`, so a slow or down instance degrades gracefully rather
than blocking the whole dashboard.

### Dashboard endpoint

```
GET /api/console/instances/{instance_id}/dashboard?since=...&completed=...
```

Returns the pre-shaped dashboard view (station rows, slot occupants, interval counters).
Supports the following query parameters:

| Param | Meaning |
|-------|---------|
| `since` | RFC3339 start of the statistics interval. Defaults to now minus `ui.default_stats_since`. |
| `completed` | Optional. When truthy (`1`, `true`, `yes`), completed slots are pruned by the `since` window instead of `ui.completed_visibility_timeout`: a job that finished inside the interval stays visible however long ago it completed. This backs the dashboard "completed" checkbox. |

Two bounds worth knowing when the toggle is on with a wide interval: the upstream station
summary lists the 200 most recent runs per station, so much older completions may be
absent from the slot rows entirely (their count is still reflected in the interval
counters), and operator-acknowledged (hidden) completed runs remain hidden.

**Slot semantics.** Since v0.7.0 the dashboard is **task-centric**: each coloured box
represents a *task*, showing the status of its **latest run** (highest `retry_index`;
ties resolved to the newest run, a real run over a run-less task, and a run-less failure
over a stale accepted observation). A retried task therefore occupies one box, not one
per attempt. The gateway de-duplicates the upstream slot occupants and requests a raised
occupant cap (at least 100) so the latest run per task is visible even on busy stations.
Accepted tasks that have no run yet (for example because their station is paused) occupy
a neutral queued box directly from the upstream summary. Run-backed slots carry an
explicit `retry_index` (including `0` for r0) and may omit the internal `run_id`;
task-only slots omit both identities. Current running, queued/accepted, and failed
occupants are ordered before completed history so expired-visibility cleanup cannot
crowd held work or actionable failures out of the visible slots.

**Dashboard row actions (operators).** Right-clicking a **station label** opens the
station menu, which additionally offers **Cancel all running** when the station has
real non-terminal runs (`running` or queued run occupants). Accepted no-run
occupancy still increases `queued_count`, but does not offer a cancel-all action
because there is no run to cancel. The action calls the cancel-all endpoint below
and does **not** touch the pause state:

```
POST /api/console/instances/{instance_id}/stations/{station_id}/cancel-all
```

The gateway pages through the station's runs, cancels each non-terminal run sequentially
(with an optional `"reason"` body passed through to every cancellation), and returns
`{cancelled, skipped, failed}` with per-run task/retry identity. Runs that are already
terminal — including those that reached a terminal state racing with the sweep, surfaced
as an upstream `409` — are reported as *skipped*, not failures. One audit entry
(`cancel_all`) records the counts.

Right-clicking a **task box** additionally offers **Delete task…** for every non-empty
box regardless of run state. It opens the delete confirmation dialog (see §10.7).
Each configured downstream station appears once as **Push to <station>**; the
optional force flag is chosen only inside the downstream push dialog.
A failed box without a run uses **Hide from view** through the task-only
acknowledgment endpoint, which uses console-local identity and never fabricates
a run retry index:

```
POST /api/console/instances/{instance_id}/tasks/{task_id}/hide?station_id=...
```

### Delete endpoints

```
DELETE /api/console/instances/{instance_id}/tasks/{task_id}[?dry_run=true]
DELETE /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}[?dry_run=true]
```

These relay the upstream cleaner for a task or a single run (identified by the stable
console identity `task_id`/`retry_index`) and are operator-only. `dry_run=true` returns
the deletion preview (counts, task/run IDs, working roots) without deleting anything.

The console never requests **cascade** deletion. A confirmed deletion of non-terminal
targets first **cancels** them and waits (bounded to a two-minute window per run, polled
every 2 s) for a terminal state before deleting: if a cancellation is refused or the
window expires, nothing is deleted and a `409` (`cancellation_failed`) is returned naming
the run that would not settle. Successful deletions are audited as `delete_task` /
`delete_run`, with a note when runs had to be cancelled first.

### Station list and station activity endpoints

```
GET /api/console/instances/{instance_id}/stations
GET /api/console/instances/{instance_id}/runs?station_id=...&station_id=...
GET /api/console/instances/{instance_id}/stations/{station_id}/runs
```

The station-list endpoint proxies the upstream `GET /api/v1/stations` response and
returns `items` with `station_id`, `station_name` when known, and `paused`. It backs the
station filter dropdown and its per-station paused markers.

The instance-level runs endpoint accepts one or more repeated `station_id` query
parameters. Requests with no non-empty `station_id` are rejected with `400
invalid_request` so a missing filter cannot become an implicit all-runs query. The
legacy path-scoped station runs endpoint remains supported for single-station clients
and uses the same query and response behavior. Both endpoints proxy the upstream
`GET /api/v1/runs` endpoint and support:

| Param | Meaning |
|-------|---------|
| `station_id` | Station filter. Repeat the parameter to select multiple stations; the instance-level endpoint requires at least one value. |
| `limit` | Page size (1–200, default: 50). |
| `cursor` | Opaque pagination cursor from a previous response's `next_cursor`. |
| `state` | Filter by run state (e.g. `running`, `failed`, `complete`). |
| `sort` | Sort column: `run_id` (default), `created_at`, or `task_id`. |
| `order` | Sort direction: `ASC` or `DESC` (default: `DESC`). |

The response includes `items`, `page_size`, `next_cursor`, `ordering`, `filters`, and
`task_only`. Sorting and cursor pagination apply across the combined multi-station
result set. `paused` is present only when exactly one station is queried; multi-station
responses omit it, and per-station paused information comes from the station-list
endpoint. `task_only` is a separate bounded collection of tasks whose upstream
`latest_retry_index` is null or absent, with `task_id`, `station_id` when known, `state`,
`created_at`, `start`, `end`, and `failure_summary` when known. It covers accepted tasks
held at admission and tasks that failed before run creation across the selected stations.
Task-only enrichment is best-effort: failure to list tasks does not fail the run page.
Run cursor, sorting, state filtering, and batch operations continue to apply only to real
run items.

### Station config endpoint

```
GET /api/console/instances/{instance_id}/stations/{station_id}/config
```

Proxies the upstream `GET /api/v1/stations/{station_id}/config` resolved station configuration
view (read-only; available to `viewer` and `operator` roles). See §10.6 for the dialog that
consumes it.

## 10.6 Station Activity View

Clicking a station label on the dashboard opens a **station activity page** in the same
browser tab for that station. The instance card **Station view →** link opens the same
page with all stations selected. The page displays task-only activity (when present)
followed by a scrollable, sortable, paginated table of runs for the selected station set.
Task detail links continue to open in a new tab.

### Station filter

The station selection is shown inline in the page title as a dropdown trigger with a
chevron. The collapsed label summarizes the selection:

- one station: the station id, e.g. `adpp_tce / watch`;
- a subset: ids joined with ` + `, truncated with `+N more` when long, e.g.
  `adpp_tce / watch + s_ndv + s_camsp` or `adpp_tce / watch + s_ndv + 3 more`;
- every configured station: `adpp_tce / all stations`;
- no stations: `adpp_tce / no stations`.

Opening the dropdown lists every configured station with a checkbox and a `paused`
marker when that station is paused. **Select all** checks every station and selects
`all stations`; **Unselect all** clears the selection, shows an empty-state prompt, and
issues no station-runs request. Checking one station from `no stations` starts a subset
containing just that station, and checking the last remaining station canonicalizes the
selection to `all stations`. The dropdown stays open while stations are toggled and
closes on outside click or `Escape`.

Selection is encoded in the hash route so reload, back/forward, and shared links work:
`#/instances/{id}/stations?mode=all`, `#/instances/{id}/stations?mode=none`, or
`#/instances/{id}/stations?stations=watch&stations=s_ndv`. A legacy single-station path
(`#/instances/{id}/stations/{station_id}`) selects that station; a pathless
`#/instances/{id}/stations` route defaults to `all stations`. Changing the selection
resets the run cursor and clears selected runs.

The filter applies one paginated, server-sorted run query across the selected stations
(one repeated `station_id` parameter per station). No separate station column is shown:
task and run identifiers already encode their destination station prefix.

### Per-station header controls

**Pause/Resume**, **Config**, and the paused badge are single-station controls. They are
enabled only when the effective selection resolves to exactly one station (including
`all stations` when the instance has one configured station). With a subset of several
stations or `no stations`, Pause/Resume and Config are disabled with a single-station
tooltip, Pause/Resume shows a neutral `Pause / Resume` label, and the paused badge is
hidden. Config opens the resolved configuration for the effective single station. Run
**Select** mode and the per-run batch actions remain available across multi-station
results.

### Task-only activity

Tasks that never created a run appear above the run table:

- **Queued — no run yet** lists accepted tasks. This includes tasks held because
  their destination station is paused. The row explains the stopped admission state and
  links to the task without a synthetic `/runs/0` reference. In multi-station and
  all-stations views the paused explanation is derived from each task's destination
  station paused state (from the station-list endpoint); when unknown, the generic
  accepted/waiting text is shown.
- **Failed before run creation** lists tasks whose preparation failed, including
  the task's `failure_summary`, so missing mandatory inputs are visible even
  though no run or working root exists.

Task-only activity is shown for every selected station; the `no stations` selection
state shows no task-only records and issues no runs request. Task-only rows do not add a
station column — the task identifier already carries the destination station prefix.

Task-only rows are not part of run sorting, cursor pagination, select-all, batch
cancel, or batch delete. Operators can open/delete accepted rows and open, retry,
or delete failed rows. Viewers can open either kind. A task-only queued row cannot
be cancelled because there is no run to cancel.

### Table columns

| Column | Description |
|--------|-------------|
| **Task ID** | The task identifier, linked to the task detail page. Adjacent runs from the same task are visually grouped via rowspan. |
| **Run** | Retry index badge (`r0`, `r1`, …), coloured by state. |
| **Created** | Run creation timestamp. |
| **Working Root** | The run's working root directory path. |
| **Status** | Coloured status button. Clicking opens the task detail page in a new tab. |
| **Actions** | Operator-only row actions (see below). |

### Sorting

On first open the table sorts by **Created** descending so the newest runs appear first.
Clicking a column header switches to that column (or toggles the sort direction when it is
already active). Sorting is server-side and applies across all pages and across the selected
station set. Available sort columns: `created_at` (initial page default), `run_id`, and
`task_id`. The underlying runs endpoint keeps `run_id` as its API default when `sort` is
omitted; the station view always sends its selected sort explicitly.

### Pagination

The table uses cursor-based pagination with a configurable page size (default: 50,
configurable via `ui.station_runs_page_size`). A page-size selector offers 10, 25, 50,
or 100 runs per page. Prev/Next buttons navigate between pages. Cursor pagination covers
the combined selected-station result set; the `no stations` state hides pagination and
shows the empty-state prompt.

### Status colours

Status buttons and run badges reuse the same colour scheme as the dashboard slots:

| State | Colour |
|-------|--------|
| running | blue |
| queued / pending | gray |
| complete | green |
| failed | red |
| cancelled | orange |

### Station config dialog

The station activity page header offers a **Config** button (next to Pause/Unpause; available to
viewers as a read-only action). It is enabled only when the effective station selection
resolves to one station; otherwise it is grayed out with a single-station tooltip. It
opens for the effective single station, not necessarily the original station path. The
modal shows the station's fully resolved configuration as a scrollable, read-only YAML
document — including the container image tag under `execution.container.image`.

The content is a **startup snapshot**: `<env:VAR>` references were expanded when the daemon
loaded `station.yaml`, and instance `definitions` references are resolved for display; per-run
runtime references (`<start>`, `<working_root>`, `prep.*`, …) are shown as literal `<key>` text.
A freshness line shows the revision's `content_hash` and `effective_at`, so you can tell whether
the view reflects the current daemon startup (restart required after config or env changes).
Values of environment variables whose names look like secrets (token, password, secret, key,
credential) are redacted as `[REDACTED]`.

The dialog fetches `GET /api/console/instances/{instance_id}/stations/{station_id}/config`,
which the gateway proxies from the upstream `GET /api/v1/stations/{station_id}/config` endpoint.

## 10.7 Destructive operations in the UI

All destructive operations are operator-only and go through the delete confirmation dialog.

### Delete confirmation dialog

Every delete (task box menu, station page trash bin, task page buttons) first opens a
modal dialog that fetches the **dry-run preview** from the gateway: per-table counts
(tasks, runs, jobs, artifacts, …), the affected task and run IDs, working roots to be
removed, and any filesystem errors. Long lists are abbreviated (`… +n more`). The
**Delete** button stays disabled until the preview loads; a failed preview or a failed
confirmation surfaces the error in the dialog. A confirmed deletion may take a while for
non-terminal targets — the relay cancels them first and waits for them to settle — and
the dialog shows a busy state (`Deleting…`) meanwhile.

### Station activity page row actions

Each run row has an **Actions** column (operators only):

- **Cancel** — enabled only for non-terminal runs (grayed for `complete`, `failed`,
  `cancelled`).
- **🗑 Delete** — available for **every** run regardless of state; opens the delete
  confirmation dialog pre-filled for that run. Non-terminal runs are cancelled first by
  the relay (see §10.5).

### Select mode

The **Select** button next to **Config** toggles a checkbox column (operators only):

- **Select all / unselect all** via the header checkbox, scoped to the current page; the
  selection persists across client-side sorting within the page.
- While active, a separate button group appears: **repeat publish selected** (for
  selected `complete`, `failed`, or `finalizing` runs), **cancel selected** (loops
  per-run cancels over the selected non-terminal runs), and **delete selected** (one
  aggregated delete dialog merging the per-run dry-run reports; deletions run
  sequentially and partial failures are surfaced).
- Run selection and batch operations remain available across multi-station and
  all-stations results; the repeat-publish dialog heading shows `selected runs` instead
  of one station id when the selection spans stations.
- Changing the station filter resets the selected runs and pagination cursor.
- Leaving select mode (**Done**) clears the selection.

### Task page

The task detail page header offers, next to **cancel**:

- **delete run** — deletes the currently selected run (confirmation dialog; on success
  the run list is refreshed and the selection cleared).
- **delete task** — deletes the whole task with all of its runs. On success the page
  navigates to the station activity page when the task's `station_id` is known, else to
  the dashboard.

Both are available in any run state; non-terminal targets are cancelled first by the
relay, exactly as the CLI `veriproc task delete` / `run delete` behaviour and the
confirmation preview describe.

### Working-root browser and log viewer

The task page browses the selected run's working root. Path resolution remains confined
to the working root; a symlink that points outside it is listed with its literal target
and an outside-working-root marker, is not navigated, and file preview or search requests
for it are rejected.

Non-text binary files show the reason preview was skipped, the byte size, and the best
available date: filesystem creation time when the platform provides it, otherwise the
modification time, labeled accordingly. Known binary/archive extensions and very large
files with non-text extensions are reported from metadata only without reading their
contents.

Text and log previews fetch a bounded head or tail window. **Load more** extends the
current preview toward the end of the file in head mode and toward the start in tail
mode; each request stays bounded by `ui.preview_max_bytes`, and an end-of-file or
start-of-file marker appears when no more content exists in that direction.

The log search box performs dynamic, whole-file search for a case-insensitive literal
substring. By default the ordinary log stays visible: the pane scrolls to and highlights
the current match in a bounded, line-aligned window around it, the navigation bar shows
the match's line number, and the `<`, `>`, and **backwards** controls move between matches.
When the loaded window already contains several matches, navigation simply moves the
highlight and scroll position within that loaded content without reloading it from disk; a
new bounded window is fetched only when the target match lies outside the loaded content.
`<` and `>` wrap at file boundaries; **backwards** reverses the search direction and
starts from the corresponding file boundary (bottom for backward, top for forward). The
navigation controls are disabled and grayed out until the query locates at least one
match. The pane does not precompute a total match count.

Checking the **filter** checkbox to the right of the search field switches the active
query to the filtered view: only matching lines (with line numbers and highlighted
matches) are shown, and additional result pages are loaded on demand. Unchecking it
returns to the ordinary log with match navigation for the same query. The inline **×**
button clears the query, current match, line number, direction, and navigation state and
restores the ordinary preview.

Search responses are bounded to at most 100 matching lines and `ui.preview_max_bytes`; an
oversized matching line is marked truncated and pagination advances past its complete
source line. Match-centered preview windows are line-aligned and likewise bounded by
`ui.preview_max_bytes`.

The gateway endpoints are:

```
GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/tree?path=...
GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/file?path=...&mode=head|tail&offset=...&around=...
GET /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/search?path=...&q=...&cursor=...&direction=forward|backward
```

`around` requests a bounded preview window around a matching line byte offset (reported
as `byte_offset` per search match and `around_offset` in the preview response).
`direction` defaults to `forward`. Search rejects an escaping path and returns
`409 file_changed` if a continuation cursor refers to a file whose size or modification
time changed.

### Repeat publication

When the selected run has validated output artifacts with publication records,
operators also see **repeat publication**. The dialog defaults to the safe
`verify` policy. `overwrite` is an explicit choice; `skip` additionally requires
an acknowledgement that the existing target is preserved **without byte
verification**. `force` (for overwrites of targets already consumed by a
downstream run) requires a non-empty reason.

The gateway resolves the stable `(task_id, retry_index)` identity and relays the
request to `POST /api/v1/runs/{run_id}/republish`. The upstream `202 Accepted`
response is shown as **queued**, never as completed. The page then polls the
normal run/artifact representations and shows terminal per-publication outcomes,
including `skipped_existing`. Acceptance and failure are audited with subject,
instance, task, and retry identity. Viewers cannot see or invoke the action.

For a run that failed at publication, the task header shows `failed` and the
publication failure reason. The execution **restart** action is hidden because
re-running the science processor is not the recovery mechanism; **repeat
publication** remains available. After an accepted repair, the same run returns
to `finalizing` and the task to `running` while publication is pending.

The station activity view's **repeat publish selected** action applies the same
common policy to all validated publications of each selected eligible run, using
the existing per-run gateway endpoint with bounded browser concurrency. The
dialog shows queued counts and independent server errors per run; a partial
success does not hide rejected runs. Ineligible selected rows such as a running
execution are shown as skipped and are not submitted. There is deliberately no
separate bulk upstream write: authorization, audit, and per-run lifecycle
semantics remain identical to single-run republication.

Gateway routes:

```
GET  /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/artifacts
POST /api/console/instances/{instance_id}/tasks/{task_id}/runs/{retry_index}/republish
```
