# 5. Configuration Reference

`veriprocd` is configured by a single YAML file (the **instance configuration**), passed
with `--config` or `VERIPROC_CONFIG`. This page documents every option, its default, and
the override rules.

> The console gateway has its own configuration — see
> [Operator Web Console](10-web-console.md). Station YAML files are documented in
> [Stations &amp; Job Orders](06-stations.md).

## 5.1 Precedence

Configuration is resolved lowest-to-highest:

1. **Built-in defaults**
2. **YAML file** (path via `--config` or `VERIPROC_CONFIG`)
3. **Environment variables** (`VERIPROC_*`)
4. **Command-line flags**

A later source overrides an earlier one only when it supplies a non-empty value.

### Daemon flags

| Flag                        | Overrides          | Notes                                          |
| --------------------------- | ------------------ | ---------------------------------------------- |
| `--config <path>`         | —                 | Path to the YAML file (or `VERIPROC_CONFIG`) |
| `--http-addr <host:port>` | `http.bind_addr` |                                                |
| `--log-level <level>`     | `log.level`      | trace\|debug\|info\|warn\|error                |
| `--log-format <fmt>`      | `log.format`     | json\|console                                  |
| `--instance-id <id>`      | `instance_id`    |                                                |
| `--db-dsn <dsn>`          | `db.dsn`         |                                                |

### Environment overrides

| Variable                             | Overrides                                                                                              |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------ |
| `VERIPROC_CONFIG`                  | config file path                                                                                       |
| `VERIPROC_INSTANCE_ID`             | `instance_id`                                                                                        |
| `VERIPROC_HTTP_ADDR`               | `http.bind_addr`                                                                                     |
| `VERIPROC_HTTP_READ_TIMEOUT`       | `http.read_timeout`                                                                                  |
| `VERIPROC_HTTP_WRITE_TIMEOUT`      | `http.write_timeout`                                                                                 |
| `VERIPROC_HTTP_SHUTDOWN_TIMEOUT`   | `http.shutdown_timeout`                                                                              |
| `VERIPROC_LOG_LEVEL`               | `log.level`                                                                                          |
| `VERIPROC_LOG_FORMAT`              | `log.format`                                                                                         |
| `VERIPROC_DB_DSN`                  | `db.dsn`                                                                                             |
| `VERIPROC_WORKING_ROOT_BASE`       | `storage.working_root_base`                                                                          |
| `VERIPROC_STATION_CONFIG_ROOT`     | `storage.station_config_root`                                                                        |
| `VERIPROC_EXECUTOR`                | `executor.type` (legacy single-executor form)                                                        |
| `VERIPROC_ACCESS_PROFILE`          | `auth.profile_path`                                                                                  |
| `VERIPROC_ALLOW_ANONYMOUS_READERS` | `auth.allow_unauthenticated_readers` (`1`/`true`/`yes`/`on`, `0`/`false`/`no`/`off`) |
| `VERIPROC_AUTH_QUOTA_PER_MINUTE`   | `auth.quota_per_minute`                                                                              |

## 5.2 Environment variable expansion in YAML files

Any value in the instance configuration file — and in every `station.yaml` and its
associated job-order template file — may reference an OS / container environment variable
using the `<env:VAR_NAME>` syntax.  The daemon expands all `<env:…>` tokens **before**
the YAML is parsed, so substitution works in any position: paths, DSNs, archive roots,
plain scalars, etc.

```yaml
# instance.yaml — all <env:…> tokens are replaced at startup
db:
  dsn: sqlite:///vpdata/<env:MY_INSTANCE_SUBDIR>/veriproc.db

storage:
  working_root_base: <env:MY_WORKING_ROOT_BASE>
  station_config_root: <env:MY_STATION_CONFIG_ROOT>

rolling_archives:
  aux:
    path: <env:MY_AUX_DIR>
  rolling-eucent:
    path: <env:MY_ROLLING_ARCHIVE>
```

**Rules:**

| Rule                                                                                                                                                                                                                                                           | Detail                                                                                                                                                  |
| -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Undefined → fatal error                                                                                                                                                                                                                                       | Every referenced variable must exist in the process environment. An undefined variable causes a startup failure that lists all missing names.           |
| VAR_NAME format                                                                                                                                                                                                                                                | Must be a valid shell identifier: `[A-Za-z_][A-Za-z0-9_]*`.                                                                                           |
| Station configs included                                                                                                                                                                                                                                       | Expansion is applied to each `station.yaml` and its job-order template file using the same environment snapshot.                                      |
| No interference with `<key>`                                                                                                                                                                                                                                 | The `<key>` / `<key.subkey>` station context-reference syntax is resolved at run time, after YAML parsing — it is unaffected by env-var expansion. |
| `$VAR` passes through verbatim | Shell-variable notation (`$VAR`, `${VAR}`) is **not** expanded. Values like `"$MY_RUNTIME_VAR"` pass through unchanged into job orders and runner scripts, where the processor resolves them at execution time. |                                                                                                                                                         |

**Typical Docker Compose usage:**

```yaml
# docker-compose.yaml
services:
  veriprocd:
    environment:
      MY_DATA_ROOT:    /mnt/data
      MY_AUX_DIR:      /mnt/data/aux.v2
      MY_PRODUCT_DIR:  /mnt/data/products/EUcent/v3
      MY_ROLLING_ARCHIVE: /mnt/data/rolling
      MY_WORKING_ROOT_BASE: /mnt/data/working-roots
      MY_STATION_CONFIG_ROOT: /config/stations
```

```yaml
# instance.yaml  (mounted into the container)
rolling_archives:
  aux:
    path: <env:MY_AUX_DIR>
    mode: read_only
    retention: keep-fixtures
  prods:
    path: <env:MY_PRODUCT_DIR>
    mode: read_only
    retention: keep-fixtures
  rolling:
    path: <env:MY_ROLLING_ARCHIVE>
    mode: read_write
    retention: keep-fixtures
```

**station.yaml can use `<env:…>` too — and pass through `$VAR` untouched:**

```yaml
# station.yaml
joborder:
  include:
    config_files:
      # <env:INSTALL_DIR> is resolved from the daemon's environment at startup.
      # $RUNTIME_VAR is left as-is; the processor expands it inside the container.
      - "<env:INSTALL_DIR>/cfg/processor.cfg"
      - "$RUNTIME_VAR/cfg/extra.cfg"
```

## 5.3 Top-level structure

```yaml
schema_version: veriproc.instance/v1   # config schema identifier
instance_id: sandbox-local             # deployment instance identifier (required)

http:        { … }                     # REST server
log:         { … }                     # logging
db:          { … }                     # state store
storage:     { … }                     # filesystem roots
naming:      { … }                     # task-id, working-root, filename policy
integrity:   { … }                     # checksum / metadata policy
definitions: { … }                     # arbitrary context injected into stations
execution_env: { … }                   # extra env vars exported to jobs
facility:    { … }                     # facility metadata (key/value)
rolling_archives: { … }                # named archive roots
publisher:       { workers: 1 }         # async publication worker count
product_categories: [ … ]              # ordered input search lists
executor:    { … }                     # executor registry
generators:  { … }                     # job-order / working-root generator identity
auth:        { … }                     # access profile & anonymous readers
```

## 5.4 `http` — REST server

| Key                  | Type          | Default            | Meaning                                                |
| -------------------- | ------------- | ------------------ | ------------------------------------------------------ |
| `bind_addr`        | `host:port` | `127.0.0.1:8080` | Address the API listens on. Must be a valid host:port. |
| `read_timeout`     | duration      | `15s`            | Max time to read a request.                            |
| `write_timeout`    | duration      | `30s`            | Max time to write a response.                          |
| `shutdown_timeout` | duration      | `15s`            | Grace period for in-flight requests on shutdown.       |

Durations use Go syntax (`500ms`, `30s`, `5m`). Timeouts must be non-negative.

```yaml
http:
  bind_addr: 0.0.0.0:8080
  read_timeout: 30s
  write_timeout: 30s
  shutdown_timeout: 15s
```

## 5.5 `log` — logging

| Key        | Type | Default  | Meaning                                                                  |
| ---------- | ---- | -------- | ------------------------------------------------------------------------ |
| `level`  | enum | `info` | `trace`\|`debug`\|`info`\|`warn`\|`error`                      |
| `format` | enum | `json` | `json` for machine ingest; `console` for human-readable color output |

Console format honors `NO_COLOR` and detects whether the output is a TTY. Requests carry a
correlation ID (`X-Correlation-ID`) that appears in log lines.

## 5.6 `db` — state store

| Key     | Type   | Default | Meaning                                     |
| ------- | ------ | ------- | ------------------------------------------- |
| `dsn` | string | —      | Data source name for the instance database. |

The supported scheme in this version is SQLite: `sqlite://<path>`. The store opens with
foreign keys and WAL enabled and a single writer connection.

```yaml
db:
  dsn: sqlite://sandbox/data/veriproc.db
```

In Docker, point the path at a writable volume, e.g. `sqlite:///data/veriproc.db`.

## 5.7 `storage` — filesystem roots

| Key                      | Type | Default         | Meaning                                                                                                                                                                                    |
| ------------------------ | ---- | --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `working_root_base`    | path | —              | Base directory under which per-run working roots are created.                                                                                                                              |
| `log_dir`              | path | —              | Optional central log directory; when set, retention audit lines are appended to `<log_dir>/retention.log`. Must not be inside `working_root_base` or an opted-in rolling archive root. |
| `station_config_roots` | list | —              | List of station config roots with optional per-root include filters (see below).                                                                                                           |
| `station_order`        | list | (sort mode)     | Optional explicit display order of station IDs; overrides `station_sort`. Unlisted stations are appended alphabetically.                                                                 |
| `station_sort`         | enum | `folder_name` | Fallback display order when `station_order` is unset: `folder_name` (global station-folder-name order across all roots) or `station_id` (global station_id-alphabetical).            |

```yaml
storage:
  working_root_base: sandbox/data/working-roots
  station_config_root: sandbox/stations
  station_order: [scen-clim, clim-l2, scene-l2]
  log_dir: sandbox/data/logs        # optional; retention.log lives here
```

### Multiple station config roots

`storage.station_config_roots` accepts a list of entries, each with a `root`
path and an optional `include` filter by station ID. At startup the daemon
scans every root and registers the union of the loaded stations. The legacy
singular `station_config_root` remains equivalent to a one-entry list with
no filter; when both are set, the singular key is appended as an extra
unfiltered root (identical paths are deduplicated, clearing the filter).

```yaml
storage:
  station_config_roots:
    - root: <env:MY_STATION_CONFIG_ROOT>          # shared station set
    - root: <env:MY_STATION_GHOST_ROOT>            # per-instance ghost stations
      include: <env:MY_STATION_GHOST_INCLUDE>      # comma-separated station IDs
```

Rules:

- `include` accepts a YAML list or a scalar; scalars are split on commas with
  whitespace trimmed, so `<env:VAR>` expansion of a comma-separated
  environment variable works. An absent, empty, or whitespace-only `include`
  loads **all** stations of that root (a misconfigured variable never
  silently disables a whole root).
- A non-empty `include` loads only stations whose `station_id` appears in the
  list; everything else in that root behaves exactly as if its folder did not
  exist: no registry entry, no duplicate-station errors, no log noise.
- The same `station_id` loaded from two roots after filtering is a fatal
  startup error naming the station and both paths.
- A configured root directory that does not exist is skipped with a startup
  warning; roots whose path expands to an empty string (env var unset) are
  dropped silently.
- `station_order` stays global and overrides `station_sort`; without it,
  `station_sort: folder_name` (default) ranks by station folder name merged
  across all roots, `station_sort: station_id` ranks by station_id — in
  both cases root membership does not affect ranking.

This replaces the earlier docker-compose bind-mount-overlay pattern for
per-instance station subsets: ghost stations can live in their own directory
(mounted once via the shared filesystem, not per-service volume blocks) and
keep relative `executable` paths, since the daemon now reads them at their
real path — which the slurm-docker executor can also resolve on compute
nodes.
Controls how task IDs, working-root paths, and filenames are generated.

### `naming.task_id_timestamp`

| Value        | Meaning                                               |
| ------------ | ----------------------------------------------------- |
| `start`    | Task ID embeds the window **start** timestamp.  |
| `creation` | Task ID embeds the task **creation** timestamp. |

### `naming.working_root`

The working-root path is built from a template plus segment definitions.

| Key                  | Example                                            | Meaning                                                   |
| -------------------- | -------------------------------------------------- | --------------------------------------------------------- |
| `path_template`    | `"{task}-{run}"` or `"{station}/{task}/{run}"` | Layout under `working_root_base`. Validated at startup. |
| `station_segment`  | `"{station_id}"`                                 | Renders the `{station}` placeholder.                    |
| `task_segment`     | `"{task_id}"`                                    | Renders the `{task}` placeholder.                       |
| `run_segment`      | `"r{retry_index}"`                               | Renders the `{run}` placeholder.                        |
| `collision_suffix` | `"-{short_run_id}"`                              | Appended if a generated path already exists.              |

Example result: `working-roots/scen2-20250703T110000000-a7sf7f-r0`, or with a collision,
`…-r0-a7sf7f`.

### `naming.filenames`

Rules for sanitizing and validating filename segments, plus a classical filename pattern
used during input matching.

| Key                    | Example                 | Meaning                                             |
| ---------------------- | ----------------------- | --------------------------------------------------- |
| `allowed_charset`    | `"A-Z a-z 0-9 - _ ."` | Permitted characters in generated segments.         |
| `replace_invalid`    | `"_"`                 | Replacement for disallowed characters.              |
| `max_segment_length` | `128`                 | Maximum length of a path segment.                   |
| `station_case`       | `preserve`            | Case handling for station segment.                  |
| `filename_pattern`   | see below               | Template describing product filenames for matching. |
| `components`         | map                     | Per-token rules (pattern, length, charset, format). |

```yaml
naming:
  filenames:
    filename_pattern: "<MISSION_ID>_<FILE_TYPE>_??_<START_TIME>_<END_TIME>_<GENERATION_TIME>_*"
    components:
      MISSION_ID:      { pattern: "CDM?", length: 4, charset: ascii }
      FILE_TYPE:       { length: 16, charset: ascii }
      START_TIME:      { format: "YYYYMMDDTHHmmSS", length: 15 }
      END_TIME:        { format: "YYYYMMDDTHHmmSS", length: 15 }
      GENERATION_TIME: { format: "YYYYMMDDTHHmmSS", length: 15 }
```

The pattern uses `<TOKEN>` placeholders, `?` for single-character wildcards, and `*` for
trailing wildcards. See [Stations &amp; Job Orders](06-stations.md) for how this drives input
selection.

## 5.9 `integrity` — checksum & metadata policy

| Key                             | Type | Default            | Meaning                                                                                                                   |
| ------------------------------- | ---- | ------------------ | ------------------------------------------------------------------------------------------------------------------------- |
| `checksum_policy`             | enum | `available_only` | `available_only`: record checksums when present; `none`: never; `required`: fail if a required checksum is missing. |
| `allowed_algorithms`          | list | `[sha256]`       | Acceptable checksum algorithms.                                                                                           |
| `record_size_when_available`  | bool | `true`           | Persist file sizes when known.                                                                                            |
| `record_mtime_when_available` | bool | `true`           | Persist modification times when known.                                                                                    |

## 5.10 `definitions` — station context

An arbitrary nested YAML mapping injected at the root of the **station context-reference
namespace**. Stations reference these values with `<name>` / `<name.path>` syntax (see
[Stations](06-stations.md)).

Top-level keys **must not** collide with reserved runtime names:
`station_id`, `station_name`, `task_id`, `retry_index`, `run_ref`, `job_id`, `start`,
`end`, `working_root`, `joborder`. The daemon rejects the config otherwise.

```yaml
definitions:
  facility:
    processing_center: SANDBOX
    environment: LOCAL
    acquisition_station: Testbed
  generic_mode: TEST
```

A station could then use `<facility.processing_center>` or `<generic_mode>` in its
arguments or job order.

## 5.11 `execution_env` — extra job environment

Custom environment variables exported into every job process, **in addition** to the
reserved `VERIPROC_*` runtime variables (see [Executors](07-executors.md)).

Rules:

- Names must be valid shell variable names (`[A-Za-z_][A-Za-z0-9_]*`).
- Names **must not** start with the reserved `VERIPROC_` prefix.

```yaml
execution_env:
  OUTPUT_VERSION: "20260531T000000"
  PROCESSING_MODE: NRT
```

## 5.12 `facility` — facility metadata

A flat string map of facility metadata available to stations and audit records.

```yaml
facility:
  processing_center: EUM
  environment: OPE
```

## 5.13 `rolling_archives` — named archive roots

A map of archive name → definition. Stations and product categories reference archives by
name with the `rolling:<name>` selector.

| Key           | Meaning                                                                                                                                                                               |
| ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `path`      | Filesystem location of the archive root.                                                                                                                                              |
| `retention` | Legacy scalar label (non-enforcing no-op, e.g. `keep-fixtures`) **or** structured retention mapping `{enabled, period, basis, keep_last, overrides}`. Structured policies are opt-in per archive. |
| `mode`      | `read_write` or `read_only` access intent. Active retention on a `read_only` archive is rejected.                                                                               |

```yaml
rolling_archives:
  aux:
    path: sandbox/rolling-archives/aux
    retention: keep-fixtures
    mode: read_write
  prods:
    path: sandbox/rolling-archives/prods
    retention: keep-fixtures
    mode: read_write
```

### Scoped retention

Retention is opt-in and daemon-owned. With no `retention` block and no station or
structured rolling-archive retention policy, the daemon keeps all data and creates no
retention log files. Scalar archive labels such as `retention: keep-fixtures` remain
accepted as non-enforcing labels.

```yaml
storage:
  working_root_base: /var/lib/veriproc/working_roots
  log_dir: /var/lib/veriproc/logs

retention:
  schedule: "0 0 3 * * *"            # seconds-first UTC cron
  scheduler_enabled: false           # staged rollout: manual sweeps only
  sweep_orphan_roots: true           # default true when working_roots is enabled
  working_roots:
    enabled: true                    # default true when block is present
    period: 28d                      # Go duration, ISO-8601 PT, or day suffix
    basis: processing-time           # only supported basis
    overrides:                       # optional per-station deviations
      - station_id: watch
        period: 7d                   # overrides central/station period
        keep_last: 5                 # newest N eligible terminal tasks
      - station_id: camsp
        period: 14d                  # period-only; keep_last defaults to 0
      - station_id: s_ich
        keep_last: 2                 # keep_last-only; period falls back below

rolling_archives:
  adpp-ra:
    path: /var/lib/veriproc/rolling.adpp
    mode: read_write
    retention:
      enabled: true
      period: 28d
      basis: mtime                   # top-level entry modification time
      keep_last: 0                   # newest N retained per rule; 0 = disabled
      overrides:                     # first matching filename glob wins
        - glob: "*SRFMAP_AX*"
          period: 400d               # deviation from the archive period
          keep_last: 1               # always retain the newest annual map
  static-aux:
    path: /var/lib/veriproc/aux
    mode: read_only
    retention: keep-fixtures         # legacy label: no cleanup
```

Rules and validation:

- `retention.schedule` uses the same seconds-first UTC cron grammar as station
  triggers. It is required when `scheduler_enabled` is true (the default) and any
  central working-root, station override, or structured archive policy is active. A
  present schedule is validated even when `scheduler_enabled: false`.
- `scheduler_enabled: false` stops automatic scheduled sweeps while leaving policies
  available to `veriproc retention run` and `POST /api/v1/maintenance/retention`.
- `working_roots.enabled: false` keeps all working-root tasks/runs/directories.
  Station overrides may set `period` or `enabled: false` (see
  [Stations §6.2](06-stations.md#retention-overrides)).
- `working_roots.overrides` is an optional list of `{station_id, period, keep_last}`
  entries. `station_id` must be non-empty and unique; each entry must set at least
  one of `period` or `keep_last`; `period` must be a positive duration and
  `keep_last` a non-negative integer. Overrides require central
  `retention.working_roots` to be enabled. Invalid, empty, duplicate, or disabled
  scope entries fail validation and identify the override field.
- Working-root effective period precedence is: central
  `working_roots.overrides[station_id].period`, then station `retention.period`,
  then central `retention.working_roots.period`. Station `retention.enabled: false`
  still opts out of all working-root cleanup. Orphan-root sweeping uses the central
  working-root period only.
- Working-root `keep_last` is an optional non-negative integer (default `0`,
  disabled) resolved per station from its override; it is only a per-station floor,
  with no top-level `keep_last`. The newest `N` eligible terminal tasks by
  processing-time creation (`created_at`, deterministic `task_id` tie-break) are
  retained even when expired. Unexpired eligible terminal tasks consume floor slots;
  active/non-terminal tasks remain skipped and do not consume slots. Protected tasks
  keep their runs and working roots. Expired tasks retained only by the floor appear
  in the report `skipped` list with reason `keep_last` and are not queued for cleanup.
- Retention periods must be positive durations accepting Go syntax (`336h`),
  ISO-8601 `PT` syntax (`PT336H`), or day suffixes (`14d`, `28d`, `1d12h`). Invalid,
  zero, or negative periods reject startup validation and identify the field. Only
  `basis: processing-time` is supported for working roots and `basis: mtime` for
  rolling archives.
- Each rolling archive opts in independently; there is no global rolling-archive
  default. `enabled: false` keeps that archive untouched. Only `basis: mtime` is
  supported in this version, and active policies on `mode: read_only` archives fail
  validation.
- Rolling `keep_last` is a non-negative integer (default `0`, disabled). Within the
  entries matched by a rule, the newest `N` by mtime are retained even when expired.
- Rolling `overrides` are matched in order against the top-level entry filename
  (`path.Match` globs); the first match wins and unmatched entries use the
  top-level `period`/`keep_last`. An override may set `period` and/or `keep_last`;
  omitted fields fall back to the top-level policy. Invalid globs, negative
  `keep_last`, or invalid override periods fail validation.
- `storage.log_dir` must not be inside `working_root_base` or an opted-in archive
  root. Without `log_dir`, retention summaries go to daemon stdout only and no
  `retention.log` file is created. Before each non-dry-run sweep the daemon verifies
  that `log_dir` and `retention.log` can be created/opened for append; if not, the
  sweep aborts before any DB, filesystem, intent, or audit change. Dry-run does not
  touch log infrastructure.
- Filesystem deletion never happens inline in policy code: sweeps enqueue durable
  cleanup intents and a bounded cleanup worker removes paths within configured
  roots. Rolling retention removes only old top-level entries under the archive
  root and never deletes artifact or publication metadata rows. Working-root
  retention purges terminal tasks/runs together with their roots, preserves
  unexpired descendants (nullable references are nullified), and sweeps only
  unreferenced old directories directly under `working_root_base`.

See [Operations §11.5.1](11-operations.md#1151-scoped-retention) for dry-run and
staged rollout guidance.

### Publication worker concurrency

`publisher.workers` bounds the number of concurrent asynchronous publication
workers (default `1`). It is independent of the dispatcher: increasing it only
allows more archive copies to run concurrently; finalization still waits for
all required publications before routing downstream.

```yaml
publisher:
  workers: 2
```

## 5.14 `product_categories` — input search lists

An **ordered** list of categories, each naming an ordered list of folders to search when
resolving inputs. Folders reference rolling archives via `rolling:<name>`. Order matters:
earlier folders win.

```yaml
product_categories:
  - name: product
    folders:
      - rolling:proc-ra
      - rolling:prods
  - name: aux
    folders:
      - rolling:aux
```

A station input declares its category; resolution scans that category's folders in order.

## 5.15 `executor` — execution backend(s)

Two equivalent forms are accepted.

### Multi-executor form (preferred)

Declare a registry of executors and a default. Stations pick an executor by setting
`execution.mode`; if a station declares none, the `default` is used.

```yaml
executor:
  default: slurm-native
  executors:
    local: {}
    stub: {}
    slurm-native:
      slurm:
        connection:
          mode: ssh            # ssh | local
          host: slurm-login.example.org
          user: veriproc
          key_file: /etc/veriproc/id_ed25519
        account: co2m
        partition: batch
        qos: default
        submit_command: sbatch
        query_command: sacct
        cancel_command: scancel
        poll_interval: 15s
        defaults:
          cpus_per_task: 4
          mem_gb: 16
          walltime: "01:00:00"
    slurm-docker:
      slurm: { connection: { mode: ssh, host: slurm-login.example.org, user: veriproc } }
      docker:
        default_mounts: ["/data:/data"]
        user: "1000:1000"
```

- `default` must name a key present in `executors`.
- Recognized types: `stub`, `local`, `slurm-native`, `slurm-docker`. SLURM types validate
  their connection/resource settings.

### Legacy single-executor form

A simpler shape for one executor; equivalent to a registry with a single entry whose
default is that type.

```yaml
executor:
  type: local          # local | stub | slurm-native | slurm-docker
  # slurm: { … }       # when type is a SLURM variant
  # docker: { … }
```

See [Executors](07-executors.md) for behavior, the runtime environment, and SLURM details.

## 5.16 `generators` — job-order & working-root identity

Records the generator identity used to build job orders and working roots, for audit and
for inclusion in fingerprints when output-affecting.

| Generator        | Key         | Meaning                                                                                   |
| ---------------- | ----------- | ----------------------------------------------------------------------------------------- |
| `job_order`    | `type`    | `system-default` (built-in) — the default renderer family.                             |
|                  | `version` | Version label recorded in audit/job orders.                                               |
|                  | `paths`   | `relative` (default) or `absolute` — how input/output paths appear in the job order. |
| `working_root` | `type`    | `system-default`.                                                                       |
|                  | `version` | Version label.                                                                            |

```yaml
generators:
  job_order:
    type: system-default
    version: local-mvp-v1
    paths: relative
  working_root:
    type: system-default
    version: local-mvp-v1
```

## 5.17 `auth` — access profile & anonymous readers

Authentication is driven by an **access profile**: a plain, passwd-like file shared by the
daemon, the CLI, and the web console, so one credential means the same thing everywhere.

| Key                                    | Type | Default     | Meaning                                                                                                                              |
| -------------------------------------- | ---- | ----------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `auth.profile_path`                  | path | —          | Access-profile file. When set, it is the credential source for `/api/v1`.                                                          |
| `auth.allow_unauthenticated_readers` | bool | `false`   | Admit **read** requests without a valid credential as an anonymous `reader`. Mutating requests always require a valid token. |
| `auth.quota_per_minute`              | int  | `0` (off) | Per-principal rate limit on mutating requests.                                                                                       |

```yaml
auth:
  profile_path: /shared/veriproc/access.profile
  allow_unauthenticated_readers: true   # viewers can watch without a token
  quota_per_minute: 120
```

**Profile format** — one entry per line, `subject:role:token`, optional `# label` after a
space; `#` comments and blank lines are ignored. Roles are `reader` (read-only) and
`operator` (read + write):

```
# access.profile — shared by veriprocd, veriproc CLI, veriproc-console
alice:operator:6f1c…  # Alice, on-call operator
bob:reader:93ab…      # Bob, read-only dashboard
```

Tokens may instead be stored in digest form: prefix the token field with `sha256:` and
place the hex SHA-256 digest of the token after it (`alice:operator:sha256:2bb80d…`).
Verification hashes the presented token once and looks up the digest, so the file never
needs to contain a usable secret. `veriproc users add` writes entries this way.

**Rules:**

- The file is re-read automatically when its size or mtime changes (checked at most once
  per 5 s), so grants and revocations take effect without restarting the daemon.
- The file is written atomically (temp file + rename) and must be mode `0600`; a looser
  permission triggers a warning at load.
- The profile is validated at startup — a malformed line refuses the boot.

**Three auth modes:**

| Profile | `allow_unauthenticated_readers` | Behaviour                                                                                                                                   |
| ------- | --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| not set | —                                | No credential source: API open (legacy sandbox mode, or `VERIPROC_AUTH_TOKENS` env tokens).                                               |
| set     | `false`                         | Credentialed: every request needs a valid token; `reader` on a mutating endpoint → `403`.                                              |
| set     | `true`                          | Credentialed + anonymous readers: **reads without a valid token** run as anonymous `reader`; mutations still require a valid token. |

**A rejected credential is treated as no credential.** With `allow_unauthenticated_readers`
enabled, a token that is *present but matches no profile entry* — a typo, a revoked
token, a value pasted with a trailing newline — is served as the anonymous `reader`
principal on read endpoints rather than refused, and the response carries
`X-VeriProc-Auth: credential-rejected` so the caller still learns their credential was
not accepted. On a mutating endpoint it is refused. The fallback never widens
capability: a rejected token buys exactly what sending no token buys.

Set `allow_unauthenticated_readers: false` to get a hard lockout instead — then every
unmatched credential is refused with `401`.

**Migration from `VERIPROC_AUTH_TOKENS`.** The legacy env format
(`subject:role:token;…`) still works when `auth.profile_path` is unset. To move to a
profile, write the same entries into a file (one per line, no `;` separator), point
`auth.profile_path` (or `VERIPROC_ACCESS_PROFILE`) at it, and drop the env var:

```bash
# before: VERIPROC_AUTH_TOKENS='alice:operator:tok1;bob:reader:tok2'
# after:
printf 'alice:operator:tok1\nbob:reader:tok2\n' > /shared/veriproc/access.profile
chmod 600 /shared/veriproc/access.profile
# instance.yaml:  auth: { profile_path: /shared/veriproc/access.profile }
```

The console's anonymous-browsing flag (`auth.allow_anonymous_browsing`, see §10) is a
**separate** dial: it governs only the gateway's own `/api/console/*` reads, while
daemon-side `allow_unauthenticated_readers` governs only direct `/api/v1` access.
Enabling one never enables the other.

## 5.18 Complete annotated example

The bundled [`sandbox/instance.yaml`](../../sandbox/instance.yaml) is a complete, working
example. A condensed version:

```yaml
schema_version: veriproc.instance/v1
instance_id: sandbox-local

http:    { bind_addr: 127.0.0.1:8080 }
log:     { level: info, format: console }
db:      { dsn: sqlite://sandbox/data/veriproc.db }
storage:
  working_root_base: sandbox/data/working-roots
  station_config_root: sandbox/stations

naming:
  task_id_timestamp: start
  working_root:
    path_template: "{task}-{run}"
    station_segment: "{station_id}"
    task_segment: "{task_id}"
    run_segment: "r{retry_index}"
    collision_suffix: "-{short_run_id}"

integrity:
  checksum_policy: available_only
  allowed_algorithms: [sha256]

definitions:
  facility: { processing_center: SANDBOX, environment: LOCAL }
  generic_mode: TEST

rolling_archives:
  aux:   { path: sandbox/rolling-archives/aux,   retention: keep-fixtures, mode: read_write }
  prods: { path: sandbox/rolling-archives/prods, retention: keep-fixtures, mode: read_write }

product_categories:
  - { name: product, folders: [rolling:prods] }
  - { name: aux,     folders: [rolling:aux] }

executor:
  type: local

generators:
  job_order:    { type: system-default, version: local-mvp-v1, paths: relative }
  working_root: { type: system-default, version: local-mvp-v1 }
```

## 5.19 Validation behavior

The daemon validates configuration at startup and refuses to start on error. Common
failures:

- empty `instance_id`;
- a `definitions` key colliding with a reserved runtime name;
- an `execution_env` name that is empty, starts with `VERIPROC_`, or is not a valid shell
  variable name;
- an invalid `naming.task_id_timestamp`, `integrity.checksum_policy`, `log.level`, or
  `log.format`;
- a malformed `http.bind_addr` or a negative timeout;
- an invalid working-root `path_template`;
- an `executor.default` not present in `executor.executors`, or an unrecognized executor
  type;
- a missing central `retention.schedule` while scheduler-enabled retention policies are
  active, an invalid retention period/basis, active retention on a `read_only` archive,
  or a `storage.log_dir` inside `working_root_base` or an opted-in archive root.
