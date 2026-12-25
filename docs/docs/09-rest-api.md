# 9. REST API

`veriprocd` exposes a versioned HTTP API under `/api/v1`. The `veriproc` CLI and the
operator console are both clients of this API. This page is the endpoint reference.

## 9.1 Conventions

- **Base path:** `/api/v1`. Health/readiness are also served at the root (`/health`,
  `/readiness`) for platform probes.
- **Content type:** JSON request and response bodies.
- **Authentication:** optional bearer token (`Authorization: Bearer <token>`); see §9.9.
- **Correlation:** send `X-Correlation-ID` to correlate a request across logs; the daemon
  generates one if absent.

## 9.2 Endpoint map

### Health
| Method | Path | Purpose |
|--------|------|---------|
| GET | `/health` and `/api/v1/health` | Liveness. |
| GET | `/readiness` and `/api/v1/readiness` | Readiness (dependencies up). |

### Tasks
| Method | Path | Purpose |
|--------|------|---------|
| POST | `/api/v1/tasks` | Submit a task. |
| GET | `/api/v1/tasks` | List/search tasks. |
| GET | `/api/v1/tasks/{task_id}` | Get a task. |
| GET | `/api/v1/tasks/{task_id}/runs` | List runs of a task. |
| POST | `/api/v1/tasks/{task_id}/retry` | Create a new retry run. |
| DELETE | `/api/v1/tasks/{task_id}` | Delete a task and its runs. |

### Runs, jobs, artifacts
| Method | Path | Purpose |
|--------|------|---------|
| GET | `/api/v1/runs` | List/search runs. |
| GET | `/api/v1/runs/{run_id}` | Get a run. |
| POST | `/api/v1/runs/{run_id}/cancel` | Request cancellation. |
| POST | `/api/v1/runs/{run_id}/promote` | Promote a duplicate to canonical. |
| POST | `/api/v1/runs/{run_id}/republish` | Enqueue publication retry for validated outputs (returns `202`). |
| GET | `/api/v1/runs/{run_id}/jobs` | List a run's jobs. |
| GET | `/api/v1/runs/{run_id}/artifacts` | List a run's artifacts. |
| GET | `/api/v1/runs/{run_id}/logs` | List a run's log artifacts. |
| DELETE | `/api/v1/runs/{run_id}` | Delete a run. |
| GET | `/api/v1/jobs/{job_id}` | Get a job. |
| GET | `/api/v1/artifacts/{artifact_id}/content` | Fetch artifact content. |

### Stations
| Method | Path | Purpose |
|--------|------|---------|
| GET | `/api/v1/stations` | List stations. |
| GET | `/api/v1/stations/summary` | Health summary (all stations). |
| GET | `/api/v1/stations/{station_id}/summary` | Health summary (one station). |
| GET | `/api/v1/stations/{station_id}/config` | Resolved station configuration view (see below). |
| DELETE | `/api/v1/stations/{station_id}` | Retire a station whose config folder is gone; `?purge=true` deletes its tasks/runs/working roots first. |
| GET | `/api/v1/stations/missing` | Store-known, non-retired stations without a config folder (prune candidates). |
| POST | `/api/v1/stations/{station_id}/pause` | Pause admission and dispatch. |
| POST | `/api/v1/stations/{station_id}/unpause` | Resume admission and dispatch. |

Pause holds accepted tasks that have no run: they stay queued without being
prepared or input-resolved and cannot fail preparation while held. Already
prepared `ready` runs stay undispatched, while dispatched and running jobs
continue to completion. Unpause releases both held tasks and ready runs without
resubmission.

Accepted tasks that have never had a run remain visible in station summaries:
they contribute to `queued_count` and appear as `kind=queued`, `state=accepted`
occupants with a `task_id` but no `run_id` or `retry_index`. Such an occupant is
task-backed, not a placeholder run. Run-backed occupants always carry
`retry_index`, including an explicit `retry_index: 0` for r0; clients can use
field presence to distinguish run identity from task-only occupancy. Once
creation of a real run starts, normal run-backed occupancy supersedes it.

Every slot occupant also carries `task_created_at`, the owning task record's
UTC creation timestamp. For run-backed occupants the value is identical across
all retries of the task and is distinct from the run's own `created_at` and
`terminal_at`; for task-only occupants it is the accepted (or failed-before-
run) task's creation time. Clients must not substitute a run timestamp when
this field is absent from an older upstream. Interval success/failure counters retain
their run/execution-based semantics; a task that fails during preparation has
no run to increment those counters and is instead visible through task records
and the console station activity view's failed task-only section.

### Split groups
| Method | Path | Purpose |
|--------|------|---------|
| GET | `/api/v1/groups` | List split groups. |
| GET | `/api/v1/groups/{group_id}` | Get a group. |
| POST | `/api/v1/groups/{group_id}/close` | Close a group (finalize fan-in). |

### Maintenance
| Method | Path | Purpose |
|--------|------|---------|
| POST | `/api/v1/maintenance/clean` | Bulk delete by filter. |
| POST | `/api/v1/maintenance/retention` | Run one on-demand retention sweep (`dry_run`, optional `station_id`). |

> Endpoint groups are only mounted if the corresponding service is configured, so a
> minimal deployment may expose a subset.

## 9.3 Submit a task

```http
POST /api/v1/tasks
Content-Type: application/json
Idempotency-Key: optional-client-key

{
  "destination": { "station_id": "scen-clim" },
  "window": { "start": "2025-07-03T11:00:00Z", "end": "2025-07-03T11:15:00Z" },
  "force": false,
  "priority": "normal",
  "split_group_id": null,
  "parent": { "task_id": null, "retry_index": null },
  "client_metadata": {}
}
```

Response `201 Created` (or `200 OK` on an idempotent re-submit):

```json
{
  "task_id": "scen-clim-20250703T110000000-a7sf7f",
  "station_id": "scen-clim",
  "start": "2025-07-03T11:00:00Z",
  "end": "2025-07-03T11:15:00Z",
  "state": "accepted",
  "force": false,
  "created_at": "2025-07-03T11:50:00Z",
  "latest_retry_index": 0,
  "latest_run_ref": "scen-clim-20250703T110000000-a7sf7f/r0"
}
```

`curl`:

```bash
curl -X POST http://localhost:8080/api/v1/tasks \
  -H 'Content-Type: application/json' \
  -d '{"destination":{"station_id":"scen-clim"},
       "window":{"start":"2025-07-03T11:00:00Z","end":"2025-07-03T11:15:00Z"}}'
```

## 9.4 List/query

List endpoints accept query parameters for filtering and `limit`/`cursor` for pagination.

- **Tasks:** `station_id` (repeatable to select multiple stations), `state`, `split_group_id`,
  `parent_task_id`, `limit`, `cursor`.
- **Runs:** `task_id`, `state`, `canonicality`, `station_id` (repeatable to select multiple stations),
  `limit`, `cursor`.
- **Groups:** `state`, `limit`.

Repeated `station_id` values select the union of matching stations, preserving global ordering and cursor
pagination across the combined result; a single `station_id` behaves as before. For example:

```bash
curl 'http://localhost:8080/api/v1/runs?station_id=scen-clim&station_id=scene-l2&limit=50'
```

Run responses expose operator-facing states. `queued` covers runs that are ready
for dispatch or already submitted to the scheduler but not yet observed running;
the raw lifecycle value is still available as `internal_state`.

```bash
curl 'http://localhost:8080/api/v1/runs?station_id=scen-clim&canonicality=canonical&limit=50'
```

## 9.5 Cancel & promote

```http
POST /api/v1/runs/{run_id}/cancel
{ "reason": "operator requested" }

POST /api/v1/runs/{run_id}/promote
{ "reason": "supersede original" }
```

`promote` requires a reason and turns a `duplicate` run canonical (routing it downstream).

## 9.6 Retry

```http
POST /api/v1/tasks/{task_id}/retry
```

Creates a new run (`r<N+1>`) for the task. See [Operations §11.3](11-operations.md).

## 9.7 Republication

### Enqueue publication retry

```
POST /api/v1/runs/{run_id}/republish
Content-Type: application/json

{
  "publication_ids": ["pub-…"],
  "on_existing": "verify | overwrite | skip",
  "force": false,
  "reason": "operator explanation"
}
```

All body fields are optional; omitting `publication_ids` selects all validated
publications of the run. `force` requires a non-empty reason and an effective
`overwrite` policy. `publication_ids`, eligibility, source artifacts, and live
claims are validated before any effect. Unknown IDs, runs without validated
outputs, and a currently `publishing` selection are rejected without enqueueing
work.

Successful requests return **`202 Accepted`**:

```json
{
  "run_id": "run-…",
  "run_ref": "TASK_ID/r0",
  "state": "finalizing",
  "internal_state": "finalizing",
  "finalization_stage": "publication",
  "failure_stage": "publication",
  "accepted": true,
  "publications": [
    {
      "publication_id": "pub-…",
      "state": "pending",
      "on_existing": "overwrite",
      "attempt_count": 2
    }
  ]
}
```

The accepted response does **not** claim completion; the worker performs the
copy later. When the target run failed at publication, acceptance reopens that
same run to `finalizing/publication` and its task to `running` if no other
required publication remains failed; no new run, retry index, or job is created.
On success the control plane resumes finalization, creates downstream tasks
exactly once, and clears the active failure marker. Execution- or
validation-failed runs and `complete` runs never change lifecycle state through
republication. `complete`-run republication is side-effect bounded to its
publication targets and never allocates a run/task/fingerprint/downstream
record.

Run and artifact representations expose `finalization_stage`, `failure_stage`,
the effective `on_existing` policy, attempt count/timestamps, verification
outcome, previous/replacement metadata, and latest-attempt details. Verification
outcomes distinguish `verified`, `verified_recorded`, `mismatch`, `unverified`
(same-size independent files), and `skipped_existing`; no checksum or full
content read is implied.

For runs with publication intents, the control plane writes
`logs/publication.log` and registers it as a log artifact with
`file_type=PUBLICATION_LOG`. It is listed by `GET /api/v1/runs/{run_id}/logs`
and its JSON metadata/content can be fetched like any other log artifact. Each
line records one terminal publication attempt: output name, archive ID,
resolved target directory, full target path, publication mode, effective
existing-target policy, attempt number, state, verification outcome, and
failure stage/reason when applicable. A failed attempt followed by a successful
republish yields two lines; duplicate delivery of the same terminal result does
not add another line. These publication events are not appended to
`run_out.log` or `run_err.log`.

## 9.8 Maintenance clean

```http
POST /api/v1/maintenance/clean
{
  "before": "2025-07-01T00:00:00Z",
  "by": "processing-window",
  "dry_run": true
}
```

Returns a report of what was (or would be) deleted.

## 9.8.1 Maintenance retention

```http
POST /api/v1/maintenance/retention
{
  "dry_run": true,
  "station_id": "SCENE-L2"
}
```

| Field | Type | Meaning |
|-------|------|---------|
| `dry_run` | bool | Evaluate selection and return projected work without DB/FS mutation, cleanup-intent creation, or `retention.log` writes. |
| `station_id` | string | Optional station filter. Restricts work to that station's working-root tasks and skips rolling-archive and orphan-root scopes. An unknown station returns an empty report. |

Unknown fields are rejected with `invalid_request`. When API auth is enabled the
endpoint requires an `operator` credential (mutating method). The response is the
structured sweep report: `dry_run`, `tasks_removed`, `runs_removed`,
`working_roots`, `orphan_roots`, `archive_entries`, `stations`, `skipped`,
`cleanup_intents`, and `errors`. Station summaries include the resolved effective
working-root `period` and skipped count; `skipped` items include activity reasons and
`keep_last` for expired tasks retained by a working-root floor. The endpoint remains
available when `retention.scheduler_enabled: false`. If non-dry-run infrastructure preflight fails
(for example `storage.log_dir` or `retention.log` is not writable), the endpoint
returns `503` with code `dependency_unavailable` before any destructive change;
`dry_run` skips the writable log preflight.

## 9.9 Error envelope

All error responses use a normalized envelope:

```json
{ "error": { "code": "not_found", "message": "resource not found" } }
```

| HTTP | Typical cause |
|------|---------------|
| 400 Bad Request | Malformed/invalid request. |
| 401 / 403 | Missing/invalid token; insufficient role. |
| 404 Not Found | Unknown resource or route. |
| 405 Method Not Allowed | Known path, wrong method. |
| 409 Conflict | Idempotency/uniqueness conflict. |
| 422 Unprocessable Entity | Domain-logic rejection. |
| 429 Too Many Requests | Quota exceeded. |
| 503 Service Unavailable | Dependency down / not ready. |
| 504 Gateway Timeout | Slow upstream. |

These map onto the CLI exit codes in [CLI §8.15](08-cli.md).

## 9.10 Authentication & authorization

When authentication is configured (an access profile or `VERIPROC_AUTH_TOKENS`), send a
bearer token:

```bash
curl -H "Authorization: Bearer <token>" http://localhost:8080/api/v1/tasks
```

- **Roles:** `reader` (read-only) and `operator` (read + write).
- **Mutating methods** (`POST`/`PUT`/`PATCH`/`DELETE`) require the `operator` role.
- **Quotas:** optional per-principal request rate limits are enforced on mutating
  requests; exceeding them returns `429`.

**Anonymous readers.** With `auth.allow_unauthenticated_readers: true`, a *missing*
credential on a read endpoint is admitted as an anonymous `reader` principal (subject
`anonymous`). Mutating requests without a credential are always rejected.

**A rejected credential falls back to the guest.** A credential that is *present but does
not match any access-profile entry* — a typo, a revoked token, a value pasted with a
trailing newline — is handled exactly like no credential at all: the read is served as the
anonymous `reader` principal when `auth.allow_unauthenticated_readers` is enabled, and it
is rejected on a mutating endpoint regardless of that flag. The downgrade never widens
capability: a rejected token buys exactly what sending no token buys, and the request is
attributed to the reserved `anonymous` subject rather than to any named profile subject.

The downgrade is never silent. A served-as-guest read carries the response header:

```text
X-VeriProc-Auth: credential-rejected
```

The header is absent when the credential was accepted, so a client can always tell the two
apart. With `auth.allow_unauthenticated_readers` disabled there is no guest to fall back to
and the credential is rejected outright — so that flag is what turns a downgrade into a
hard lockout.

**Rejections are self-describing:**

| Status | When | Body |
|--------|------|------|
| `401` | No credential (and anonymous readers off, or a mutating request) | `missingCredentialMessage` — names `Authorization: Bearer <token>` and the roles available. |
| `401` | Credential present but unknown, and no anonymous guest to fall back to (or a mutating request) | `invalidCredentialMessage` — states no access-profile entry matches; asks an operator to grant a reader or operator token. Carries `WWW-Authenticate: Bearer … error="invalid_token"`. |
| `403` | `reader` calling a mutating endpoint | `insufficientRoleMessage` — states operator authorization is required. |

None of these responses echo the presented token.

When authentication is not configured, the API is open (suitable only for trusted local
deployments).

## 9.11 Middleware chain

Every request passes through correlation-ID injection, request logging, panic recovery,
authentication, and quota enforcement before reaching a handler — so logs, auth, and rate
limits apply uniformly across all endpoints.
