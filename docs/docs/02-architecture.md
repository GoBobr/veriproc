# 2. Architecture

This page explains how VeriProc is structured, how data flows through it, and how the Go
packages map onto responsibilities.

## 2.1 Components

VeriProc has three deployable components and two kinds of durable storage.

```mermaid
flowchart TB
  subgraph Clients
    Browser["Browser"]
    CLI["veriproc CLI"]
  end

  subgraph Console["veriproc-console (gateway)"]
    CG["polling gateway + static webapp"]
    CDB[("console SQLite<br/>tokens, audit, UI state")]
  end

  subgraph Daemon["veriprocd (one per instance)"]
    API["REST API (httpapi)"]
    Disp["dispatcher loop"]
    Pub["publisher loop"]
    Rec["reconciler loop"]
    IDB[("instance SQLite<br/>tasks, runs, jobs, artifacts…")]
  end

  subgraph FS["Shared filesystem"]
    WR["working roots"]
    RA["rolling archives"]
  end

  Exec["Executor backend<br/>(local / SLURM)"]

  Browser --> CG
  CG --> CDB
  CG -->|HTTP v1 API| API
  CLI -->|HTTP v1 API| API
  API --> IDB
  Disp --> IDB
  Disp --> Exec
  Exec --> WR
  Pub --> RA
  Disp --> WR
```

- **`veriprocd`** is one instance of the control plane. It exposes the REST API and runs
  three background loops: the **dispatcher** (admit → dispatch → poll → finalize), the
  **publisher** (push validated outputs to rolling archives), and the **reconciler**
  (recover stale runs). Only the control plane accesses the instance database. Publication
  intents and attempts are durable rows; the publisher receives claimed assignments and
  returns observed results through narrow interfaces. It is an in-process data-plane
  worker today, with a transport boundary that can be replaced by an API-backed agent.
  Finalization never copies publication bytes, and a slow archive copy cannot block the
  dispatcher or API.
- **`veriproc-console`** is an independent gateway. One console can front *several*
  upstream `veriprocd` instances. It keeps its own small SQLite database for console
  tokens, audit, and UI state, and serves the pre-built web bundle.
- **`veriproc` CLI** is stateless: every state-changing operation goes through the API.

## 2.2 Authoritative records

VeriProc deliberately splits authority between two stores:

| Concern | Authority |
|---------|-----------|
| Control state (tasks, runs, jobs, manifests, fingerprints, provenance) | The instance database (SQLite) inside `veriprocd` |
| Artifact bytes (job orders, inputs, outputs, logs) | The shared filesystem (working roots and rolling archives) |

This separation is what makes recovery tractable: the database can be replayed and
reconciled against the filesystem, and the filesystem holds the durable, science-relevant
bytes.

## 2.3 Request and processing flow

A task moves from submission to completion through the dispatcher's four-phase loop.

```mermaid
sequenceDiagram
  participant C as Client (CLI/Console)
  participant API as veriprocd API
  participant DB as instance DB
  participant D as dispatcher
  participant X as executor
  participant FS as working root

  C->>API: POST /api/v1/tasks (station, window)
  API->>DB: validate + persist task (state: accepted)
  API-->>C: 201 Created (task_id, run_ref r0)

  loop every tick (~250ms)
    D->>DB: admit accepted tasks -> create run (preparing)
    D->>FS: resolve inputs, write manifest + job order
    D->>DB: run -> ready
    D->>X: dispatch ready run (submit job)
    X-->>D: scheduler job id (run -> running)
    D->>X: poll active jobs
    X-->>D: terminal status
    D->>FS: validate outputs, write log artifacts
    D->>DB: decide canonicality, finalize (run -> complete)
    D->>DB: route downstream tasks (if canonical)
  end
```

The detailed state machine and the input → manifest → job-order → dispatch pipeline are
described in [Concepts & Lifecycle](03-concepts.md).

## 2.4 Package map

The daemon and CLI are implemented under `internal/`. The table maps each package to its
responsibility so you can navigate the source.

| Package | Responsibility |
|---------|----------------|
| `internal/config` | Load and validate `instance.yaml`; defaults < file < env < flags precedence |
| `internal/policy` | Declarative naming (task IDs, working-root templates, filenames) and integrity (checksums) policy |
| `internal/store` | Database-agnostic persistence facade over SQLite; repositories for every aggregate; migrations |
| `internal/stations` | In-memory station registry, filesystem loader, and context-reference resolution |
| `internal/tasks` | Task intake, validation, idempotency, and query |
| `internal/runs` | Core orchestration: prepare, dispatch, poll, finalize, cancel, promote, retry, downstream routing, and the dispatcher loop |
| `internal/groups` | Split-group (fan-out/fan-in) coordination and aggregation |
| `internal/executor` | Executor interface and implementations: `stub`, `local`, `slurm-native`, `slurm-docker`; registry |
| `internal/publication` | Transport-neutral assignment/result executor for worker processes (no store or HTTP dependency) |
| `internal/publisher` | Bounded publication worker; resolves each record's archive independently and has no store dependency |
| `internal/reconciler` | Periodic recovery of stale runs using executor exit markers |
| `internal/triggers` | Station schedule trigger parsing (seconds-first cron), window derivation, and the daemon scheduler loop with persisted slot watermarks |
| `internal/cleaner` | Deletion of tasks/runs with working-root cleanup; filtered maintenance clean |
| `internal/duration` | Shared positive duration parsing (Go, ISO-8601 `PT`, day suffix) |
| `internal/cleanup` | Transport-neutral durable cleanup assignment/result worker boundary and local guarded remover |
| `internal/retention` | Scoped retention policies, UTC cron scheduler, scanners, audit logging, cleanup-intent adapter and on-demand sweep |
| `internal/fileops` | Metadata-identity verification and staged publication primitives (atomic copy/move, symlink, directory replacement) |
| `internal/canonjson` | Deterministic, key-sorted JSON used for fingerprint hashing |
| `internal/auth` | Bearer-token authentication, `viewer`/`operator` roles, per-principal quotas |
| `internal/health` | Liveness/readiness aggregation for probes |
| `internal/httpapi` | REST handlers, routing, auth middleware, normalized error envelope |
| `internal/logging` | Structured logging (zerolog) with correlation IDs and console/json formats |
| `internal/console` | Operator console gateway: upstream polling, dashboard aggregation, static serving |
| `internal/version` | Build-time version metadata (version, commit, build date, API version) |

The three `main` packages live under `cmd/`: `cmd/veriprocd`, `cmd/veriproc`, and
`cmd/veriproc-console`.

The daemon runs a trigger scheduler loop alongside the dispatcher, reconciler, publisher,
and sweeper. For each due slot of a station-declared `triggers` entry it creates a normal
task through the task service (including stations with no inputs), using the slot-derived
window, station revision, and optional trigger args/env. Slot idempotency on
`(station_id, trigger_id, slot)`, watermarks, and skipped-overlap outcomes are persisted
in `trigger_state` and `trigger_slots`; triggered runs also receive
`VERIPROC_TRIGGER_ID` and `VERIPROC_TRIGGER_SLOT` in their runtime environment.

When retention policies are configured, the daemon also runs a retention scheduler
(unless `retention.scheduler_enabled: false`) and a cleanup worker. Scheduled sweeps
evaluate working-root, orphan-root, and per-archive scopes directly without creating
tasks/runs or calling HTTP, and enqueue durable `cleanup_intents`; the worker claims
intents, verifies allowed-root containment and symlink safety, removes targets, and
records `cleanup_attempts` results with stale-claim recovery on startup. Before any
non-dry-run sweep mutates state, a preflight verifies the configured retention audit log
path is writable; failure aborts the sweep before DB purges, cleanup-intent creation, or
filesystem cleanup.

## 2.5 Technology

- **Language:** Go (module `github.com/eum/veriproc`).
- **Persistence:** `modernc.org/sqlite` (pure-Go SQLite, no cgo). The store opens with
  foreign keys and WAL enabled, a single writer connection, and a busy timeout. The store
  is a facade designed so other backends can be added without changing callers.
- **Logging:** `zerolog`.
- **Config & data formats:** `gopkg.in/yaml.v3`; canonical JSON for fingerprints.
- **IDs:** `github.com/google/uuid` for internal identities.
- **Frontend:** a Preact bundle built with Vite under `webapp/`, served by the console.

## 2.6 Design intent in one paragraph

The control-plane contract (task → run → job → job order → working root) is stable across
execution backends and deployment sizes. Everything output-affecting is captured in a
processing fingerprint so deduplication is safe. Each run is isolated in its own working
root and driven only through a generated job order. State is durable and reconcilable, so
a crash never duplicates canonical work. These properties — determinism, isolation,
durable recovery, safe deduplication, explicit provenance, and executor portability — are
the load-bearing ideas; the rest of the system serves them.
## Appendix: Specification diagrams

Diagrams preserved from the normative specification
(originally the chapter-2 system architecture specification; source document removed; see git history) as as-built reference material.

### Input selection algorithm (§2.7.4)

```mermaid
flowchart TD
  A[Declared station input] --> B[Resolve folder references]
  B --> C[Lookup input category in top-level product_categories]
  C --> D{Station overrides category in rolling_folders?}
  D -- Yes --> E[Use station override folders]
  D -- No --> F[Use top-level category folders]
  E --> G[Expand rolling archive IDs to paths]
  F --> G
  G --> H[Resolve effective filename_pattern and substitute FILE_TYPE when present]
  H --> I[Scan every configured folder in user-priority order]
  I --> J[Parse candidate entry names under filename_pattern before filesystem inspection]
  J --> K[Filter by object kind, declared input, window_match, and margins]
  K --> L{Any valid candidates?}
  L -- No --> M{Input mandatory?}
  M -- Yes --> N[Fail preparation]
  M -- No --> O[Record optional input missing]
  L -- Yes --> FA[Apply declared filter rules in order]
  FA --> FB{All candidates eliminated?}
  FB -- Yes --> M
  FB -- No --> P[Group candidates by file_type, start_time, and end_time]
  P --> Q[Select one winner per group by generation_time, suffix, folder priority, then stable path]
  Q --> R[Record manifest entries with grouping keys and winner comparison metadata]
  R --> S[Symlink selected filesystem objects into working_root/input]
```

### Run lifecycle state machine (§2.10.1)

```mermaid
stateDiagram-v2
  [*] --> pending
  pending --> preparing
  preparing --> ready
  preparing --> failed
  ready --> dispatched
  dispatched --> running
  running --> finalizing
  running --> failed
  finalizing --> complete
  finalizing --> failed
  dispatched --> cancelled
  running --> cancelled
  failed --> [*]
  complete --> [*]
  cancelled --> [*]
```

### Output validation and publication flow (§2.12.1)

```mermaid
flowchart TD
  A[Scheduler reports terminal success] --> B[Validate mandatory outputs in working_root/output]
  B --> C{Validation passed?}
  C -- No --> D[Run failed with failure_stage=validation]
  C -- Yes --> E[Persist output artifacts and pending publication intents]
  E --> F{Required publications?}
  F -- No --> J[Advance finalization: routing]
  F -- Yes --> G[Async publication worker claims one intent]
  G --> H[Apply verify/overwrite/skip to target]
  H --> I{All publications terminal?}
  I -- Pending --> G
  I -- Failed --> K[Run and task failed with failure_stage=publication]
  I -- Published --> J
  J --> L[Evaluate task-out.yaml or default downstream routing]
  L --> M[Completion transaction: downstream tasks exactly once]
  M --> N[Run complete]
  K --> O[Audited same-run republish reopens finalizing]
  O --> G
```

### Simple linear downstream routing (§2.13.4)

```mermaid
flowchart LR
  A[Parent task: scen1] --> B[Run completes]
  B --> C[Validate outputs]
  C --> D[Read task-out.yaml or default downstream]
  D --> E[Create child task: scen2]
  E --> F[Resolve scen2 inputs]
```

### Fan-out/fan-in downstream routing (§2.13.4)

```mermaid
flowchart TD
  A[Parent task window] --> B[Splitter run]
  B --> C[Create split group]
  C --> D1[Child task 1]
  C --> D2[Child task 2]
  C --> D3[Child task N]
  D1 --> E[Child completion registry]
  D2 --> E
  D3 --> E
  E --> F{Readiness policy satisfied?}
  F -- No --> E
  F -- Yes --> G[Create aggregation task]
  G --> H[Aggregation run]
```