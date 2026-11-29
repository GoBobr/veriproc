# Proposal

## Why

The operator console dashboard renders one execution box per *run*, so a task that was retried (or
promoted) several times produces several boxes for the same task — a misleading picture of how much
work a station holds. At the same time the operator's incident workflow ("I see a problem — stop
everything on this station, then clean up") has no console path: cancelling every running job means
clicking boxes one by one, and cleanup requires dropping to the CLI, because the destructive
capabilities (task/run deletion with a dry-run preview) already exist upstream but are not surfaced
in the web UI.

## What Changes

- **Task-centric dashboard boxes.** Each station row box represents a *task*, colored by the status
  of the task's latest run, instead of one box per run. The gateway fetches a slot cap larger than
  the visible count and deduplicates occupants to one per task before truncating.
- **Cancel all running (station scope).** New "Cancel all running" action in the station
  right-click menu. It cancels every non-terminal run of that station through the existing per-run
  upstream cancel endpoint (loop at the gateway); it does **not** pause the station. Per-run
  outcomes (cancelled / already-terminal / failed) are reported back.
- **CLI station cancel sweep.** `veriproc cancel --station STATION_ID [--reason TEXT] [--yes]`
  extends the existing cancel command with a station-scoped sweep that cancels every non-terminal
  run of the station through the same per-run upstream cancel endpoint (thin-client loop with
  pagination); per-run outcomes are listed and the exit code maps the worst per-run outcome.
- **CLI cancel confirmation prompt.** The existing `cancel` command replaces its unconditional
  `--yes` requirement with an interactive y/N confirmation prompt when standard input is a
  terminal (single-run and sweep alike); non-interactive invocations still require `--yes`.
- **Delete capability in the console.** New gateway relays for upstream task and run deletion
  (`DELETE /api/v1/tasks/{task_id}` and `DELETE /api/v1/runs/{run_id}`), always non-cascade
  (cascade stays CLI-only for now). A new confirmation dialog shows the upstream dry-run report —
  the same information the CLI prints (per-table counts, task/run IDs, working roots) — with
  OK / dismiss actions before the destructive call is issued.
- **Main pane task-box menu**: adds "Delete task…" opening the confirmation dialog.
- **Station view page**: each run row gains a Cancel button (grayed out for terminal runs) and a
  trash-bin Delete button; a "Select" toggle next to Config adds a checkbox column with
  "select all" / "unselect all" and a separate button group "cancel selected" / "delete selected"
  visible only while select mode is active.
- **Task page**: header gains "delete task" and "delete current run" buttons next to cancel, each
  opening the confirmation dialog; after a task is deleted the page navigates away.

No changes to the upstream REST API surface, executor, or persistence schema: all destructive and
cancellation primitives already exist and are reused as-is. The CLI gains a station-scoped cancel
mode layered on the same per-run endpoint.

## Capabilities

### New Capabilities

(none — all behavior belongs to the existing `console` capability)

### Modified Capabilities

- `console`: slot rendering becomes task-centric; the station context menu gains cancel-all; the
  task-box context menu, station activity table, and task detail page gain delete (and select-mode
  batch) actions; the gateway minimum API surface grows task/run delete relays and a
  cancel-all-station-runs route; the upstream capability slice extends to task/run deletion with
  dry-run reports; the station summary contract gains the oversized-fetch-then-deduplicate rule.
- `cli`: the cancel command gains a station-scoped sweep mode (`--station`) that lists the
  station's runs and requests cancellation of every non-terminal run through the existing per-run
  cancel endpoint, with per-run outcome reporting and worst-outcome exit-code mapping.

## Impact

- **Layers affected**: console (`internal/console` gateway + `webapp/` frontend) and CLI
  (`cmd/veriproc`). The REST API (`internal/httpapi`) and executor layers are untouched; the
  gateway and CLI reuse existing upstream endpoints unchanged.
- **CLI** (`cmd/veriproc`): `cmdCancel` station sweep mode, usage/help text, CLI tests, and
  `docs/docs/08-cli.md`.
- **Gateway** (`internal/console`): `dashboard.go` (task-centric deduplication in
  `ExpandStationRow`), `gateway.go` (upstream slot fetch cap), `upstream.go` (delete clients),
  `handlers.go` + `router.go` (new routes, audit entries), `db.go` (audit action values).
- **Frontend** (`webapp/src`): `api/client.ts` + `api/types.ts`, `components/StationRow.tsx`,
  `components/DeleteDialog.tsx` (new), `pages/StationPage.tsx` (row actions + select mode),
  `pages/TaskPage.tsx` (delete buttons), `styles.css`.
- **Docs**: `docs/docs/10-web-console.md` (dashboard box semantics, cancel-all, delete flows) and
  `docs/docs/09-rest-api.md` only insofar as console-relayed routes are listed there.
- **Compatibility**: dashboard slot JSON keeps its current shape (`kind`, `run_id`, `task_id`,
  `retry_index`, …) with fewer, task-deduplicated entries — no field renames. New routes are
  additive. Hidden-run acknowledgment keys (task_id + retry_index) are unaffected.
