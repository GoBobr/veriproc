# 8. CLI Reference

`veriproc` is a thin HTTP client over the daemon's v1 REST API. It keeps **no local
control-plane state**: every state-changing command is an API call. This page documents the
global options, every subcommand, output formats, and exit codes.

## 8.1 Global options

Global flags may appear in any position and are stripped before subcommand parsing.
Precedence is **flags > environment > defaults**.

| Flag | Env | Default | Meaning |
|------|-----|---------|---------|
| `--api-url <url>` | `VERIPROC_API_URL` | `http://localhost:8080` | Daemon base URL. |
| `--token <token>` | `VERIPROC_TOKEN` | — | Bearer token for authenticated daemons. |
| `--output <fmt>`, `-o` | `VERIPROC_OUTPUT` | `table` | `table`, `json`, or `yaml`. |
| `--timeout <dur>` | `VERIPROC_TIMEOUT` | `30s` | HTTP client timeout (Go duration). |

```bash
export VERIPROC_API_URL="http://localhost:8080"
export VERIPROC_OUTPUT="table"
veriproc station list
```

## 8.2 Command summary

| Command | API mapping |
|---------|-------------|
| `submit` | `POST /api/v1/tasks` |
| `task get <task_id>` | `GET /api/v1/tasks/{id}` |
| `task list` | `GET /api/v1/tasks` |
| `task delete <task_id>` | `DELETE /api/v1/tasks/{id}` |
| `run get <run_ref>` | `GET /api/v1/runs/{id}` |
| `run list` | `GET /api/v1/runs` |
| `run jobs <run_ref>` | `GET /api/v1/runs/{id}/jobs` |
| `run republish <run_ref>` | `POST /api/v1/runs/{id}/republish` |
| `run delete <run_ref>` | `DELETE /api/v1/runs/{id}` |
| `artifact list --run <run_ref>` | `GET /api/v1/runs/{id}/artifacts` |
| `logs <run_ref>` | `GET /api/v1/runs/{id}/logs` |
| `cancel <run_ref>` | `POST /api/v1/runs/{id}/cancel` |
| `promote <run_ref>` | `POST /api/v1/runs/{id}/promote` |
| `group list` | `GET /api/v1/groups` |
| `group get <id>` | `GET /api/v1/groups/{id}` |
| `group close <id>` | `POST /api/v1/groups/{id}/close` |
| `station list` | `GET /api/v1/stations` |
| `station summary` | `GET /api/v1/stations/summary` |
| `station pause <id>` | `POST /api/v1/stations/{id}/pause` |
| `station unpause <id>` | `POST /api/v1/stations/{id}/unpause` |
| `station remove <id>` | `DELETE /api/v1/stations/{id}` (retire; `--purge` also deletes its tasks/runs/working roots) |
| `station prune` | `GET /api/v1/stations/missing` + `DELETE /api/v1/stations/{id}` per station (`--purge`, `--yes`) |
| `clean` | `POST /api/v1/maintenance/clean` |
| `retention run` | `POST /api/v1/maintenance/retention` |
| `users list` | local (access-profile file) |
| `users add` | local (access-profile file) |
| `users revoke` | local (access-profile file) |
| `health` | `GET /health` |
| `readiness` | `GET /readiness` |
| `version` | local (optional `--check-api`) |

## 8.3 `submit`

Create a task.

| Flag | Required | Meaning |
|------|----------|---------|
| `--station <id>` | yes | Destination station. |
| `--start <ts>` | yes | Window start (see [timestamp formats](#815-timestamp-formats)). |
| `--end <ts>` | yes | Window end (see [timestamp formats](#815-timestamp-formats)). |
| `--force` | no | Force a (non-canonical) replay run. |
| `--priority <p>` | no | Priority hint. |
| `--idempotency-key <k>` | no | Idempotency-Key; equal key + content returns the same task. |
| `--split-group <id>` | no | Associate with a split group. |

```bash
veriproc submit --station scen-clim \
  --start 2025-07-03T11:00:00Z --end 2025-07-03T11:15:00Z
```

## 8.4 `task`

```bash
veriproc task get <task_id>
veriproc task list [--station_id <id>] [--state <state>] \
                   [--split_group_id <id>] [--parent_task_id <id>] \
                   [--limit <n>] [--cursor <c>]
veriproc task delete <task_id> [--dry-run] [--force]
```

- `task list` supports filters `station_id`, `state`, `split_group_id`, `parent_task_id`,
  plus `limit`/`cursor` for pagination.
- `task delete` removes a task and all its runs; `--dry-run` previews, `--force` skips the
  confirmation prompt.

## 8.5 `run`

```bash
veriproc run get <run_ref>          # run_ref = TASK_ID/rN (or internal run id)
veriproc run list [--task_id <id>] [--state <state>] [--canonicality <c>] \
                  [--station_id <id>] [--limit <n>] [--cursor <c>]
veriproc run jobs <run_ref>
veriproc run delete <run_ref> [--dry-run] [--force]
```

`run list` filters: `task_id`, `state`, `canonicality` (`canonical`/`duplicate`/`forced`),
`station_id`, with `limit`/`cursor`.

Table columns: `RUN REF`, `EXECUTOR TYPE`, `EXECUTION NODE`, `WORKING ROOT`,
`STATE`, `ELAPSED`, `FAILURE REASON`, `CREATED AT`. `ELAPSED` shows the
scheduler-reported wall-clock runtime of the run's most recent job (e.g.
`00:04:12`); it is `-` when no job has reported an elapsed time yet.

### Interactive paging

In table mode, list commands (`run list`, `task list`, `group list`) page
through results automatically:

- **Interactive terminal** (stdin and stdout both a TTY): after each page that
  has more results, the CLI prompts `-- SPACE: next page, Q: stop --`.
  Pressing SPACE fetches and renders the next page; pressing Q stops and
  prints the `--cursor` value to resume later. When the operator continues,
  the prompt line is erased and the next page's column header is rendered in
  its place, so the hint appears to disappear and the listing reads as one
  continuous table.
- **Piped or redirected stdout** (e.g. `veriproc run list | less`): no
  prompting; the CLI fetches and renders **all pages** so the downstream
  consumer receives the complete result set. Multiple API requests may be
  made; server ordering is preserved.
- **Column headers are printed only on the first page**; continuation pages
  fetched automatically (piped mode) append rows directly so multi-page
  output reads as one continuous table. In interactive mode the prompt line
  is erased on continue and the next page's header takes its place.
- **JSON/YAML output**: single-page passthrough with the pagination envelope
  preserved; the `--cursor` resume hint is printed to stderr when more pages
  exist.

Paging only applies to table output; machine-readable modes are never
interactive (Spec §6.9).

## 8.6 `artifact` and `logs`

```bash
veriproc artifact list --run <run_ref> [--type <logical_type>]
veriproc logs <run_ref>
```

`artifact list` lists a run's tracked artifacts, optionally filtered by logical type.
`logs` retrieves the run's log artifacts.

Besides the processor's `run_out.log` and `run_err.log`, a run with publication
intents exposes a control-plane-owned `publication.log` through the same API.
It has one line per terminal publication attempt, including the published
output name, archive target directory and full target path, publication mode
(`copy`/`move`/`symlink`/`hardlink`), effective `on_existing` policy, attempt
number, resulting state, and verification outcome. Failed attempts include
failure stage and reason; a later republish appends a new attempt line while
preserving the earlier history. Publication events are never appended to the
processor stdout/stderr logs.

## 8.7 `cancel` and `promote`

```bash
veriproc cancel [--yes] [--reason "<text>"] (--station <station_id> | <run_ref>)
veriproc promote <run_ref> --reason "<text>"
```

- `cancel` requests cancellation of an active run. Whether the job is actually stopped
  depends on executor support.
- `cancel --station <station_id>` sweeps the station: every non-terminal run
  (`running`, `queued`, …) is cancelled sequentially, following list pagination. Terminal
  runs (`complete`, `failed`, `cancelled`) are skipped. `--reason`, when given, is passed
  to every cancellation request. A station with no non-terminal runs prints
  `nothing to cancel` and exits `0`.

**Confirmation policy.** Both forms ask for confirmation before issuing any request:

- When stdin is a terminal, the CLI prompts `cancel …? [y/N]` identifying the run
  (run id, and state when known) or the sweep's station and non-terminal run count.
  Answering `n` or pressing `Ctrl-D` prints `aborted` to stderr and exits `0` with no
  request issued. The default answer is **No** — plain `Enter` aborts.
- `--yes` skips the prompt entirely.
- When stdin is not a terminal (scripts, pipes) and `--yes` is absent, the command
  refuses with a usage error (exit `2`).

**Sweep outcomes and exit codes.** Each swept run is reported as `accepted` (cancel
requested) or `completed` (run already terminal when the cancel landed); per-run
failures are printed to stderr and do **not** abort the sweep. The exit code reflects the
worst per-run outcome:

| Outcome | Exit code |
|---|---|
| all runs cancelled | `0` |
| nothing to cancel | `0` |
| at least one run's cancel rejected with HTTP 409 | `5` (conflict) |
| at least one run's cancel failed otherwise | mapped from the HTTP status (e.g. `7` unavailable, `6` auth) |

- `promote` forces a `duplicate` run to become canonical (reason required), routing it
  downstream. Use when a duplicate's outputs should supersede the original.

## 8.8 `run republish`

```bash
veriproc run republish [--publication PUB_ID]... [--on-existing verify|overwrite|skip] \
  [--force --reason "<text>"] [--yes] TASK_ID/rN
```

`run republish` calls only the documented republish endpoint. It **enqueues**
publication of already-validated outputs and renders the `202 Accepted`
accepted/current states; it never waits for file movement and never creates a
new run, retry index, task, or scheduler job. Repeating the command is
idempotent for the same logical publication.

- `--publication` is repeatable and defaults to all publications of the run.
- `--on-existing` sends the explicit effective policy. `skip` preserves an
  existing target and can surface `verification_outcome=skipped_existing`; it
  does not claim a byte match.
- `--force` is an audited overwrite override for targets already consumed as
  downstream inputs and requires `--reason` and `--on-existing overwrite`.
- `--on-existing overwrite` requires a terminal confirmation; non-interactive
  use must pass `--yes`. Declining the prompt exits `0` without a POST.
- Server rejections map to the normal failure exits (for example `409` →
  exit `5`) and preserve the upstream error message.

The endpoint returns `202` even when current state is still `pending`; use
`run get` or artifact/publication summaries to observe the eventual result.
For a run/task that failed at publication, an accepted request reopens the
same run to `finalizing/publication` and the task to `running` when no other
required publication remains failed. It does not create a new run or scheduler
job; execution retry remains a separate operation.

## 8.9 `group`

```bash
veriproc group list [--state <state>] [--limit <n>]
veriproc group get <split_group_id>
veriproc group close <split_group_id>
```

Lists/inspects split groups (with `member_count`, `canonical_count`, `failed_count`) and
closes a group to finalize fan-in. See [Operations §11.4](11-operations.md).

## 8.10 `station`

```bash
veriproc station list
veriproc station summary
veriproc station pause <station_id>
veriproc station unpause <station_id>
veriproc station remove [--purge] <station_id>
veriproc station prune [--purge] [--yes]
```

`summary` returns a per-station health overview. `pause`/`unpause` stop or resume admission
of new work for a station.

`remove` retires a station whose config folder no longer exists (e.g. after a rename or
delete). Retirement hides the station from `station list`, the console, and the web
console, while its historical tasks, runs, and revision rows stay intact and queryable.
With `--purge` the station's tasks, runs, and on-disk working roots are deleted first
(same cascade as `task delete --cascade`). Removing a station that still has a config
folder on disk is refused — remove the folder and restart the daemon first.

`prune` retires **all** stations that are registered in the store but have no config
folder (the same set the daemon warns about at startup). It lists the candidates first
and asks for confirmation unless `--yes` is given; `--purge` applies the purge semantics
above to each retired station. Use it to clean up after renaming several stations.

## 8.11 `clean`

Bulk deletion by time cutoff.

| Flag | Default | Meaning |
|------|---------|---------|
| `--before <ts>` | — | Delete tasks at or before this timestamp. |
| `--after <ts>` | — | Delete tasks at or after this timestamp. |
| `--by <basis>` | `processing-time` | Cutoff basis: `processing-time` (created_at) or `processing-window` (sensing window). |
| `--station <id>` | — | Restrict cleanup to this destination station id. |
| `--dry-run` | false | Report what would be deleted without deleting. |
| `--force` | false | Skip the confirmation prompt. |

```bash
veriproc clean --before 2025-07-01T00:00:00Z --by processing-window --dry-run
veriproc clean --before 2025-07-01T00:00:00Z --by processing-window --station SCENE-L2 --force
veriproc clean --after 20260709 --before 20260715T000000 --station SCENE-L2 --force
```

Timestamps accept the formats listed in [§8.16 Timestamp formats](#816-timestamp-formats).

Canonical runs are protected by the daemon's cleaning rules; see
[Operations §11.5](11-operations.md).

## 8.11.1 `retention run`

Run one immediate retention sweep using the daemon's configured policies.

```bash
veriproc retention run [--dry-run] [--station STATION_ID] [--force]
```

| Flag | Default | Meaning |
|------|---------|---------|
| `--dry-run` | false | Report projected cleanup without DB/FS mutation, intents, or `retention.log` writes. |
| `--station <id>` | — | Restrict the sweep to that station's working-root tasks; skips orphan-root and rolling-archive scopes. Unknown station is an empty no-op. |
| `--force` | false | Skip the confirmation prompt after the dry-run preview. |

Without `--dry-run` the command first requests a dry-run preview, prints it, and asks
for confirmation unless `--force` is set. The real sweep returns the structured report
in the selected global output mode (`table`, `json`, or `yaml`). API validation errors
map to exit code 3 as usual; infrastructure preflight failures (HTTP 503
`dependency_unavailable`) map to exit code 7 and perform no destructive cleanup.
Station summaries in JSON/YAML output report each station's resolved effective period,
and tasks retained by a working-root `keep_last` floor are shown in the skipped output
with reason `keep_last`. Retention remains available with
`retention.scheduler_enabled: false`.

```bash
veriproc retention run --dry-run
veriproc retention run --dry-run --station SCENE-L2
veriproc retention run --force
```

## 8.12 `users` — access-profile management

```bash
veriproc users list   [--profile PATH]
veriproc users add    [--profile PATH] [--label TEXT] <subject> <reader|operator>
veriproc users revoke [--profile PATH] <subject>
```

These commands edit the shared access-profile file **locally** — no API call is made, so
they work even when the daemon is down. The profile path is resolved from `--profile`,
then `VERIPROC_ACCESS_PROFILE`, then the CLI configuration default.

- `list` prints `subject`, `role`, and `label` per entry. It never prints a token.
- `add` mints a fresh high-entropy token (`crypto/rand`, 64 hex chars), stores it in the
  file in digest-marked (`sha256:`) form, writes the file atomically, and prints the
  plaintext token **exactly once** — store it now, it cannot be shown again.
- `revoke` removes the subject's entry and rewrites the file atomically.

**Operator gate.** `add` and `revoke` require the caller's own credential — `--token` or
`VERIPROC_TOKEN` — to resolve to an `operator` entry *in the profile file being edited*.
A missing credential, an unknown credential, or a `reader` entry all refuse the operation
with exit code `6` and leave the file unchanged. The web console has **no** user-management
capability by design.

```bash
# bootstrap: grant yourself operator (token printed once)
VERIPROC_TOKEN=<your-operator-token> veriproc users add --label "Carol" carol operator
# grant read-only access
VERIPROC_TOKEN=<your-operator-token> veriproc users add bob reader
# inspect (no tokens shown)
veriproc users list
# revoke
VERIPROC_TOKEN=<your-operator-token> veriproc users revoke bob
```

## 8.13 `health`, `readiness`, `version`

```bash
veriproc health         # GET /health
veriproc readiness      # GET /readiness
veriproc version [--check-api]   # local version; --check-api also queries the daemon
```

## 8.14 Output formats

- `table` (default) — human-readable columns.
- `json` — raw API JSON.
- `yaml` — YAML rendering of the response.

Use `json`/`yaml` for scripting; `table` for interactive use.

## 8.15 Guest fallback on a rejected credential

Against a daemon with `auth.allow_unauthenticated_readers: true`, a read command whose
credential was **rejected** (a typo, a revoked token, a stale `VERIPROC_TOKEN` left in a
shell profile) is still served — as an anonymous, read-only guest. The CLI says so, once
per invocation, on stderr:

```console
$ veriproc --token $STALE_TOKEN run list
veriproc: warning: the supplied credential was rejected by the server; served as an anonymous guest (read-only). Check VERIPROC_TOKEN / --token.
```

The command still exits `0`, because the read itself succeeded — the warning is
diagnostic, not an error. It never echoes the credential value.

A **mutating** command is not covered by the fallback: the daemon rejects a rejected
credential on a mutating endpoint, and the CLI exits `6`.

## 8.16 Exit codes

| Code | Name | Meaning |
|------|------|---------|
| 0 | OK | Success. |
| 1 | Generic | Unclassified error. |
| 2 | Usage | Bad arguments/flags. |
| 3 | Validation | Request failed validation. |
| 4 | NotFound | Resource does not exist. |
| 5 | Conflict | Idempotency/uniqueness conflict. |
| 6 | Auth | Authentication/authorization failure. |
| 7 | Unavailable | Service or dependency unavailable. |
| 8 | Indeterminate | Outcome could not be determined. |

These map onto the HTTP status codes returned by the daemon (see
[REST API](09-rest-api.md)).

## 8.17 Timestamp formats

The `--start`, `--end` (submit), `--before`, and `--after` (clean) flags accept
the following timestamp formats. All results are normalized to UTC; forms without
an explicit timezone are interpreted as UTC.

| Format | Example | Notes |
|--------|---------|-------|
| RFC 3339 with timezone | `2026-07-09T07:46:19.651Z` | Fractional seconds optional. Offset form (`+01:00`) also accepted. |
| RFC 3339 without timezone | `2026-07-09T07:46:19` | Interpreted as UTC. Fractional seconds optional. |
| Compact UTC seconds | `20260709T074619` | 15 chars: `YYYYMMDDTHHmmSS`. |
| Compact UTC milliseconds | `20260709T074619651` | 18 chars: `YYYYMMDDTHHmmSSmmm`. |
| ISO 8601 date | `2026-07-09` | Midnight UTC. |
| Compact date | `20260709` | Midnight UTC. |
