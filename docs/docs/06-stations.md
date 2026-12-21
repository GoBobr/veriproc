# 6. Stations & Job Orders

A **station** is a configured processing algorithm. You onboard one by writing a YAML file
under `storage.station_config_root` (or any entry of `storage.station_config_roots`);
the daemon loads all station files at startup and
tracks each as an immutable **revision** keyed by a content hash. This page documents the
station schema, context references, input resolution, and job-order rendering.

## 6.1 Where stations live

```text
sandbox/stations/
  station-a/station.yaml
  station-b/station.yaml
  …
```

Each station directory contains a `station.yaml` and may contain co-located resources
(scripts, schemas) referenced by the station. The directory is exposed to the job at
runtime as `VERIPROC_STATION_DIR` (see [Executors](07-executors.md)).

## 6.2 Station schema

A complete example (sandbox station A):

```yaml
station_id: statA
station_name: Scenario 2 ingest
schema_version: veriproc.station/v1

description: |
  Selects two rolling-archive inputs, writes a JSON output, publishes it back
  to proc-ra, and triggers statB.

execution:
  mode: local                 # executor type; falls back to executor.default if omitted
  executable: ./scripts/run.sh

joborder:
  format: yaml                # none | yaml | json | toml
  name: joborder.yaml         # output filename in the working root
  include:
    dyn_params:               # algorithm-facing variable params (root of the job order)
      mode: NOMINAL
      CpuCores: 12
    temporary_folder: ./temp
    config_files: [schemas]
    facility:
      processing_center: <facility.processing_center>   # context reference
      environment: <facility.environment>
      acquisition_station: <facility.acquisition_station>

inputs:
  - file_type: CLI_1B_RAD______
    category: product          # one of the configured product_categories
    window_match: overlaps     # none | overlaps | within_window | covers_window
    margins: [0, 0]            # [before, after] seconds added to the window
    mandatory: true
  - file_type: CO2_1A_GEO______
    category: product
    window_match: overlaps
    margins: [0, 0]
    mandatory: true
  - file_type: SCE_2__CAMF___AX
    category: aux
    object_kind: directory     # match a directory rather than a file
    window_match: overlaps
    margins: [0, 0]
    mandatory: true

outputs:
  - file_type: SCE_2__ICM______
    mandatory: true
    publish:
      rolling_archive: proc-ra # publish validated output back to this archive
      mode: copy               # copy | move | symlink | hardlink

downstream:
  - station_id: statB          # route a downstream task on canonical success
```

### Field reference

| Section          | Key                                       | Meaning                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| ---------------- | ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| top              | `station_id`                            | Unique station identifier referenced by tasks and `downstream`.                                                                                                                                                                                                                                                                                                                                                                                                  |
| top              | `station_name`                          | Human-readable name.                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| top              | `schema_version`                        | Station schema identifier (`veriproc.station/v1`).                                                                                                                                                                                                                                                                                                                                                                                                               |
| top              | `description`                           | Free text.                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `execution`    | `mode`                                  | Executor type to use (`local`, `stub`, `slurm-native`, `slurm-docker`). If omitted, `executor.default` is used.                                                                                                                                                                                                                                                                                                                                          |
| `execution`    | `executable`                            | Program/script to run, relative to the station directory or absolute.                                                                                                                                                                                                                                                                                                                                                                                              |
| `execution`    | `args`                                  | Optional argument list; context references are resolved per element.                                                                                                                                                                                                                                                                                                                                                                                               |
| `execution`    | `resources` / `slurm` / `container` | Optional per-station execution hints for SLURM/Docker. `container.entrypoint` (see below) overrides the image ENTRYPOINT. `resources.mem_gb` and `resources.cpus_per_task` become `sbatch --mem` / `--cpus-per-task` requests (sizing hints by default). With `resources.enforce_container_limits: true` they additionally become hard `docker run --memory` / `--cpus` container caps in `slurm-docker` mode; omitted resources stay unlimited. |
| `joborder`     | `format`                                | `none` (no file), `yaml`, `json`, or `toml`.                                                                                                                                                                                                                                                                                                                                                                                                               |
| `joborder`     | `name`                                  | Output filename for the job order in the working root.                                                                                                                                                                                                                                                                                                                                                                                                             |
| `joborder`     | `include`                               | Station-provided fields placed at the **root** of the job order.                                                                                                                                                                                                                                                                                                                                                                                             |
| `joborder`     | `meta`                                  | When `false`, omit the generated `veriproc_meta` group from the file (audit is still recorded out of band).                                                                                                                                                                                                                                                                                                                                                    |
| `joborder`     | `preprocess_script`                     | Optional path to an executable run **before** the job order is rendered. Its stdout (`KEY=VALUE` lines) is injected into the context as `<prep.KEY>` / `.PrepVars["KEY"]`.                                                                                                                                                                                                                                                                             |
| `joborder`     | `preprocess_args`                       | Argument list passed to `preprocess_script`; supports `{input:FILE_TYPE}` tokens and context references.                                                                                                                                                                                                                                                                                                                                                       |
| `inputs[]`     | `file_type`                             | The product/aux file type to resolve.                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `inputs[]`     | `category`                              | Which `product_categories` entry to search.                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `inputs[]`     | `window_match`                          | Selection rule (see below).                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `inputs[]`     | `source`                                | `rolling` (default — window matching over category folders) or `upstream` — the file list comes from the creating task's task-out `inputs:` payload (see §6.6).                                                                                                                                                                                                                                                                                           |
| `inputs[]`     | `margins`                               | `[before, after]` seconds widening the match window.                                                                                                                                                                                                                                                                                                                                                                                                             |
| `inputs[]`     | `mandatory`                             | If true, the run fails when no match is found.                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `inputs[]`     | `object_kind`                           | `file` (default) or `directory`.                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `inputs[]`     | `filter`                                | Optional list of filter rules applied after window matching (see below).                                                                                                                                                                                                                                                                                                                                                                                           |
| `outputs[]`    | `file_type`                             | Declared output type, validated after execution.                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `outputs[]`    | `mandatory`                             | If true, the run fails if the output is missing.                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `outputs[]`    | `multiple`                              | If true, capture **all** files matching the output pattern as individual artifacts instead of only one. Required for fan-out outputs (one file per slot/granule); see [Multi-file outputs](#multi-file-fan-out-outputs). Defaults to false.                                                                                                                                                                                                                   |
| `outputs[]`    | `directory`                             | Custom directory where the workload writes this output. Supports context references (e.g. `<working_root>/output2/`). Defaults to `<working_root>/output/`. The daemon resolves this path, writes it into the `outputs[].directory` field of the job order, and looks in this directory during output validation.                                                                                                                                            |
| `outputs[]`    | `publish`                               | Optional: `rolling_archive` target and `mode` (`copy`/`move`/`symlink`/`hardlink`). See [Publication modes](#publication-modes).                                                                                                                                                                                                                                                                                                                                                                                    |
| `downstream[]` | `station_id`                            | Stations to route to on canonical success.                                                                                                                                                                                                                                                                                                                                                                                                                         |
| top | `retention` | Optional per-station working-root retention override: `period` (positive duration) and/or `enabled: false` to keep this station's tasks. See [Retention overrides](#retention-overrides). |

### Schedule triggers

A station may declare time-based `triggers` so the daemon creates tasks on a cron
schedule; no host crontab or CLI call is needed. Triggers are part of the station
definition and station revision, so editing them requires a daemon restart like any other
station edit.

```yaml
triggers:
  - id: daily-scan                # unique within the station
    schedule: "0 0 16 * * *"      # 6-field seconds-first UTC cron
    window:                       # optional generic window rule
      span: 336h                  # 14 days
      end_offset: 24h             # ending 24h before the slot
    force: true                   # optional, default true
    concurrency: skip             # skip (default) | allow
    missed: skip                  # skip (default) | once
    args: ["--soft"]              # appended after execution.args
    env:                          # merged over instance execution_env
      SCAN_MODE: scheduled
```

- **Schedule grammar:** evaluated in UTC. Six whitespace-separated fields are ordered
  `seconds minutes hours day-of-month month day-of-week`; five fields are accepted as the
  standard minute/hour/day-of-month/month/day-of-week form with seconds set to zero.
  Wildcards, lists, ranges, and steps are supported. The finest resolution is one slot
  per second.
- **Task window:** when `window` is omitted, the task window is the interval from the
  previous schedule slot to the current slot. When `window` is declared, the window is
  `[slot - end_offset - span, slot - end_offset)`. All bounds are UTC at second
  resolution.
- **`force`:** defaults to `true`, which bypasses the duplicate-fingerprint guard during
  run preparation. It never bypasses trigger slot idempotency: each
  `(station_id, trigger_id, slot)` creates at most one task.
- **`concurrency`:** `skip` (default) records the slot as skipped when an earlier task
  from the same trigger is still active; `allow` creates concurrent tasks.
- **`missed`:** `skip` (default) discards slots missed during daemon downtime or station
  pause and waits for the next slot; `once` creates one task for the most recent missed
  slot. Freshly loaded triggers initialize their watermark without backfilling history.
  Paused stations skip due slots and advance their watermark.
- **`args` / `env`:** trigger args are appended after `execution.args`; trigger env
  entries override `execution_env` for that trigger's runs. Keys using the reserved
  `VERIPROC_` prefix are rejected. Values follow station context resolution and are
  included in the processing fingerprint.
- **Runtime variables:** triggered runs receive `VERIPROC_TRIGGER_ID` and
  `VERIPROC_TRIGGER_SLOT` (RFC 3339 UTC slot timestamp); non-triggered runs do not.
- **Visibility:** triggered task summaries/details include `trigger_id` and
  `scheduled_slot`; the station config endpoint includes the validated `triggers` list.

A watcher-style station typically declares `inputs: []`, `outputs: []`,
`joborder.format: none`, `downstream: mode task_out`, and triggers with a lookback window:

```yaml
triggers:
  - id: daily-lookback
    schedule: "0 0 16 * * *"
    window: { span: 336h, end_offset: 24h }
  - id: realtime
    schedule: "30 9,21 * * * *"
    window: { span: 24h }
```

Manual scans remain ordinary task submissions (`veriproc submit --station watch ...`).

### Retention overrides

A station may refine central working-root retention for tasks destined for that
station. Without an override, the central `retention.working_roots.period` applies.
`enabled: false` opts the station out and keeps all its tasks.

```yaml
retention:
  period: 7d
```

Set `enabled: false` (period may be omitted) to keep a station's tasks indefinitely:

```yaml
retention:
  enabled: false
```

- `period` accepts the same positive Go, ISO-8601 `PT`, and day-suffixed durations as
  the instance retention policy; invalid values fail station loading and identify
  `retention.period`.
- Overrides are part of the station definition/content hash and appear in the station
  config view (`retention`).
- An active override requires central `retention.working_roots` to be enabled, and
  requires a central `retention.schedule` when the daemon retention scheduler is
  enabled. Misconfigured overrides fail daemon startup rather than being ignored.

### Input window-match rules

| Value                                       | Selects inputs that…                            |
| ------------------------------------------- | ------------------------------------------------ |
| `none`                                    | are not time-filtered.                           |
| `overlaps`                                | overlap the (margin-adjusted) processing window. |
| `within_window` (a.k.a. `fully_within`) | fall fully inside the window.                    |
| `covers_window`                           | fully cover the window.                          |

Selection uses the classical filename pattern from `naming.filenames` (the `<TOKEN>`
template with `?`/`*` wildcards) to parse start/end times from candidate filenames, then
applies the window rule and the category folder order. Earlier folders in the category win.

### Input candidate filters

After window matching, each input may declare a `filter:` list. Filters are applied in
order; a candidate must pass every rule to survive.

**`filename_component` rule** — keeps only candidates whose parsed value for the named
component matches a reference value. The reference is supplied in exactly one of two ways:

- **`source_file_type`** — compare against the same component extracted from the first
  already-resolved winner of the named file type (must appear earlier in the `inputs`
  list):

```yaml
inputs:
  - file_type: CO2_1A_GEO______     # resolved first
    category: product
    window_match: overlaps
    mandatory: true

  - file_type: AX_____MHF____AX
    category: aux
    window_match: overlaps
    mandatory: true
    filter:
      - rule: filename_component
        component: MISSION_ID        # keep only candidates whose MISSION_ID ...
        source_file_type: CO2_1A_GEO______  # ... matches the GEO winner's MISSION_ID
```

- **`equals_to`** — compare against a constant string. The value may contain station
  context references (`<key>` resolved from instance `definitions` at match time) or
  environment variable references (`<env:VAR>` expanded at startup):

```yaml
inputs:
  - file_type: AX_____MHF____AX
    category: aux
    window_match: overlaps
    mandatory: true
    filter:
      - rule: filename_component
        component: MISSION_ID
        equals_to: <mission_id>      # from instance definitions: { mission_id: CDM1 }
  # or:
        equals_to: <env:MISSION_ID>  # from environment variable, expanded at startup
```

| Field                | Required                                     | Meaning                                                                                                                                        |
| -------------------- | -------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `rule`             | yes                                          | Filter rule name. Currently only `filename_component` is supported.                                                                          |
| `component`        | for `filename_component`                   | Parsed filename component to compare (e.g. `MISSION_ID`). Case-insensitive.                                                                  |
| `source_file_type` | one of `source_file_type` or `equals_to` | `file_type` of the already-resolved input to take the reference value from. Must not be the same `file_type` as the filtered input itself. |
| `equals_to`        | one of `source_file_type` or `equals_to` | Constant string to compare against. May contain `<key>` context references or `<env:VAR>` expansion tokens.                                |

**Behaviour details:**

- Filters are applied _after_ window matching and _before_ interval grouping and winner
  selection.
- For `source_file_type`: if the source has not yet been resolved at the time the filter
  runs (e.g. it appears later in the `inputs` list), the filter is silently skipped and
  all candidates survive.
- For `equals_to`: if the value contains a context reference (`<key>`) that cannot be
  resolved from `definitions`, the filter is skipped with a warning log. `<env:VAR>`
  references are always resolved at startup — a missing variable is a fatal startup error.
- If every candidate is rejected by a filter rule, the input resolves to no winners and
  the reason message names the rule. A mandatory input then fails the run in `preparing`.

## 6.3 Context references

Station configuration values can reference the **station context** — a namespace built
from instance `definitions`, `execution_env`, the station's own config, and reserved
runtime keys. Two syntaxes:

| Form                         | Example                                            | Behavior                                                                      |
| ---------------------------- | -------------------------------------------------- | ----------------------------------------------------------------------------- |
| **Full reference**     | `<facility>` or `<facility.processing_center>` | Replaces the whole value, **preserving type** (scalar, map, or list).   |
| **Embedded reference** | `out_<generic_mode>_v1`                          | Interpolated into a string; the reference **must resolve to a scalar**. |

References are resolved in:

- `execution.args` (each element),
- `joborder.include` (all leaves),
- and other string-valued station fields.

Reserved runtime keys available in the context include `station_id`, `station_name`,
`task_id`, `retry_index`, `run_ref`, `job_id`, `start`, `end`, `working_root`,
`instance_root`, and `joborder`. Do **not** define instance `definitions` with these
names — the daemon rejects that (see [Configuration §5.9](05-configuration.md)).

`instance_root` is the absolute path of the directory that contains the loaded
`instance.yaml` config file. It is particularly useful for referencing scripts or
auxiliary files that ship alongside the instance config:

```yaml
joborder:
  preprocess_script: <instance_root>/scripts/extract_meta.py
```

```yaml
# Instance definitions (instance.yaml)
definitions:
  facility: { processing_center: EUM, environment: OPE }
  generic_mode: NOMINAL

# Station uses them
execution:
  args: ["--center", "<facility.processing_center>", "--mode", "<generic_mode>"]
joborder:
  include:
    facility: <facility>          # full ref -> the whole map is inserted
    tag: "run-<task_id>"          # embedded ref -> scalar interpolation
```

## 6.4 Job-order rendering

The job order is the **only** orchestration-visible interface presented to the algorithm.
The system-default renderer supports `yaml`, `toml`, `json`, and `none`.

### Document layout (default renderer)

- **Root of the document:** workload-facing fields — `order`, `inputs`, `outputs` — plus
  station-declared fields from `joborder.include` (e.g. `dyn_params`, `log_level`).
- **`veriproc_meta` group:** VeriProc-owned audit and identity fields (schema version,
  station identity, task identity, retry index, run reference, manifest reference,
  generator identity). Set `joborder.meta: false` to omit this group from the file while
  keeping the audit record out of band.

`paths: relative` vs `absolute` (set under `generators.job_order`) controls whether input
and output paths in the job order are relative to the working root or absolute.

### Inputs in the job order

- Inputs are emitted as a single **flat list** when `file_type` is globally unique among
  the station's declared inputs.
- Each input entry may resolve to **one or many** filesystem objects of the same
  `file_type`, and an object may be a regular file or a directory.
- `source: upstream` inputs appear here exactly like window-matched ones — the manifest
  (and therefore the job order) lists the staged symlinks in `input/`, with no renderer
  changes (see §6.6 for the `task-out.yaml` `inputs:` payload).

### Job-order preprocess script

When `joborder.preprocess_script` is set, VeriProc executes the script (or any
executable) **before** rendering the job order. The script can inspect resolved input
files and print dynamic parameters to stdout; those are then available to the renderer
as context references.

#### How it works

1. The script is executed with the arguments from `preprocess_args` (after token and
   context-reference expansion).
2. Every line printed to **stdout** must be `KEY=VALUE` (blank lines and lines starting
   with `#` are ignored). Any other line format — or a non-zero exit code — immediately
   fails the run.
3. The extracted variables are available in the renderer's context under the `prep`
   namespace:
   - **Default renderer:** `<prep.KEY_NAME>` inside `joborder.include` values.
   - **Template renderer:** `{{ index .PrepVars "KEY_NAME" }}` inside the template.

#### `{input:FILE_TYPE}` token in `preprocess_args`

Each element of `preprocess_args` may contain one or more `{input:FILE_TYPE}` tokens.
Each token is replaced by the **space-joined absolute (or relative) paths** of all
present manifest entries of that file type. If no present entries match the given type,
the expansion fails and the run is aborted.

Context references (`<name.path>`) in `preprocess_args` and in `preprocess_script` are
resolved against the standard station context (same namespace as `execution.args`).

#### Type casting with `:type`

Prep-script output values are always strings. When a `<prep.KEY>` reference is used
in a YAML joborder field that expects a number or boolean, append a **type-cast
suffix** to convert the value automatically:

| Syntax                | Result type               | Example                                     |
| --------------------- | ------------------------- | ------------------------------------------- |
| `<prep.KEY:int>`    | 64-bit integer            | `start_scanline: <prep.MIN_SCANLINE:int>` |
| `<prep.KEY:float>`  | 64-bit float              | `threshold: <prep.THRESHOLD:float>`       |
| `<prep.KEY:bool>`   | boolean                   | `verbose: <prep.VERBOSE:bool>`            |
| `<prep.KEY:string>` | string (trims whitespace) | `label: <prep.LABEL:string>`              |

Without a cast suffix the value stays a string, which yaml.v3 may quote when the
content looks like a number or timestamp. With `:int` / `:float` / `:bool` the YAML
is rendered as an unquoted native scalar.

#### Example — default renderer

```yaml
joborder:
  format: yaml
  preprocess_script: <instance_root>/scripts/scan_range.sh
  preprocess_args:
    - "{input:SCE_DATA}"
  include:
    start_scanline: <prep.MIN_SCANLINE:int>
    end_scanline: <prep.MAX_SCANLINE:int>
    n_scanlines: <prep.N_SCANLINES:int>
    log_level: DEBUG
```

The script receives the resolved path to the `SCE_DATA` input file as `$1` and is
expected to print:

```text
MIN_SCANLINE=6825
MAX_SCANLINE=7444
N_SCANLINES=620
```

The rendered job order will contain the resolved values at the root.

#### Example — template renderer

```yaml
joborder:
  renderer: template
  format: yaml
  preprocess_script: <instance_root>/scripts/scan_range.sh
  preprocess_args:
    - "{input:SCE_DATA}"
  template: |
    start_scanline: {{ index .PrepVars "MIN_SCANLINE" }}
    end_scanline: {{ index .PrepVars "MAX_SCANLINE" }}
    run_ref: {{ .RunRef }}
```

#### Failure behaviour

| Condition                                                                 | Result                                                    |
| ------------------------------------------------------------------------- | --------------------------------------------------------- |
| Script exits with non-zero code                                           | Run transitions to `failed`; task is marked `failed`. |
| Stdout contains a line that is not `KEY=VALUE`, blank, or `#` comment | Run transitions to `failed`.                            |
| `{input:FILE_TYPE}` references a type with no present entries           | Run transitions to `failed`.                            |

The failure message always names the script and the underlying cause.

### `format: none`

When `format` is `none`, no job-order file is written. The execution context is still
frozen by the resolved manifest plus the execution arguments and environment.

## 6.5 The working root at runtime

When the job runs, its working root contains:

```text
<working-root>/
  joborder.yaml          # generated job order (name from joborder.name)
  input/                 # symlinks to all resolved input objects
  output/                # default directory for algorithm outputs
  logs/                  # stdout/stderr and run logs
  manifest.*             # frozen input selection
  task-out.*             # optional downstream routing descriptor written by the algorithm
```

The algorithm reads its inputs through `input/`, writes outputs and logs within the
working root, and may emit a task-output descriptor to drive downstream routing.

### Custom output directories

By default all outputs are expected in `<working-root>/output/` and the job order carries
that path. When an output needs a different directory (e.g. a second output type that must
land in a distinct sub-folder) you can declare a `directory` field on the output:

```yaml
outputs:
  - file_type: GHG_2__REMOTAP__
    mandatory: true
    directory: <working_root>/output2/
    publish:
      rolling_archive: rolling-orbit
      mode: copy
```

The value is resolved against the station context (so `<working_root>` becomes the
run's absolute working-root path), written into the job order under `outputs[].directory`,
and used by the daemon when validating produced files after execution. The workload must
therefore create the directory itself and write its output there — for example:

```sh
mkdir -p "$VERIPROC_WORKING_ROOT/output2"
cp result.nc "$VERIPROC_WORKING_ROOT/output2/"
```

Any context reference accepted by `joborder.include` can be used in `directory`,
including `<instance_root>`, `<task_id>`, and instance-level `definitions` keys.

### Multi-file (fan-out) outputs

By default an output declaration captures a **single** filesystem object. When the
workload writes one file per forecast slot, granule, or sub-window, declare
`multiple: true`; otherwise only one matching file is kept and the rest are never
recorded as artifacts or published:

```yaml
outputs:
  - file_type: SCE_2__CAMF___AX
    mandatory: true
    multiple: true           # one file per 3-hour slot, 9 per run
    publish:
      rolling_archive: adpp-ra
      mode: copy
```

With `multiple: true`, every object matching the effective filename pattern (or the
output `pattern` glob) is recorded as a separate artifact and published independently.
Matching uses the same rules as single-output validation, and a mandatory output still
fails the run when no match exists.

### Publication modes

`publish.mode` controls how a validated output is placed into the target rolling archive:

| Mode | Behavior |
|------|----------|
| `copy` (default) | Real byte-for-byte copy via a temporary `.part` file and atomic rename. Produces an independent file (separate inode) and works across filesystems, at the cost of extra disk space and copy time. |
| `move` | `rename` when source and archive share a filesystem; otherwise copy + delete of the source. The working-root artifact is removed. |
| `symlink` | The archive entry is a symbolic link pointing back at the working-root output; no data is copied. |
| `hardlink` | The archive entry is a hard link to the working-root output: same inode, no extra disk space, but both paths must be on the same filesystem. Not supported for directory outputs. |

Use `copy` when the archive must hold an independent long-lived object (the working-root
output may be cleaned up later), `hardlink` when both locations share a filesystem and
disk space matters, and `symlink` when a link back to the producing run is acceptable.

### Existing-target policy (`on_existing`)

Validated output publication is **asynchronous**. Finalization first persists artifact and
pending publication records, then moves the run through `finalization_stage=publication` to
`routing` only after every required publication is terminal. A terminal publication failure
moves the run and task to `failed` with `failure_stage=publication` and a queryable failure
reason, so they do not remain presented as active work. No downstream task is created from
unpublished data. An explicit, audited same-run republish reopens that recoverable failure
to `finalizing`/`running`; it does not allocate a new run or scheduler job. The dispatcher
and API stay responsive while a large copy is in progress.

`publish.on_existing` controls what happens when the archive target already exists:

| Policy | Behavior |
|--------|---------|
| `verify` (default) | Inspect metadata without reading file contents. A size mismatch is a conflict; the same recorded identity is an idempotent success; a same-size independent file is `unverified` and fails conservatively. |
| `overwrite` | Replace the existing target through the same staged/atomic path. If an existing run has already selected that target as an input, overwrite is refused unless a forced, reasoned republish is used. |
| `skip` | Explicitly keep an existing target and record success with `verification_outcome=skipped_existing`. It does not claim a byte match. If the target is absent, the object is published normally. |

Verification never computes checksums or opens the whole file just to compare bytes. It uses
object kind, size, device/inode identity, mtime, symlink link text, and the identity recorded
before the atomic rename. A failed `verify`/`unverified` attempt does not make the existing
foreign target authoritative for the next attempt. Operator republish is explicit and audited; see
[CLI §8.8](08-cli.md#88-run-republish) and [REST API §9.7](09-rest-api.md#97-republication).

## 6.6 Downstream routing

When a run completes as **canonical**, the backend:

1. reads the optional task-output descriptor from the working root,
2. creates downstream tasks for each `downstream[]` entry (and any routes the algorithm
   declared),
3. carries the routing history forward and records provenance links,
4. optionally coordinates a split group for fan-in.

Duplicate and forced runs do **not** route downstream.

### Upstream-declared input file lists (`task-out.yaml` `inputs:`)

Sometimes the upstream station — not the window matcher — must decide the concrete input
file list of a downstream job order. The typical case is files whose names cannot be
time-parsed by the naming grammar (e.g. VIIRS/NSIDC `VNP10A1.A2026298.h32v11....h5`),
where window matching is powerless.

The mechanism is the task-out descriptor's `inputs:` payload, combined with a
`source: upstream` input declaration on the consuming station:

```yaml
# upstream station writes <working_root>/task-out.yaml:
schema_version: veriproc.task-out/v1
downstream:
  - key: day-298
    station_id: srfich
    window:
      start: "20261025T000000"
      end: "20261025T235959"
    inputs:
      - file_type: VNP10A1_H5
        files:
          - /data/rolling/viirs/VNP10A1.A2026298.h32v11.001.h5
          - /data/rolling/viirs/VNP10A1.A2026298.h32v12.001.h5
```

```yaml
# downstream station declares the input as upstream-sourced:
inputs:
  - file_type: VNP10A1_H5
    category: product
    source: upstream
    mandatory: true
```

Rules and behaviour:

- The payload is **typed and validated** at parent finalization: every listed file must
  exist at task-out read time, and each `file_type` must be declared as an input of the
  target station. Violations fail the parent run with a clear `failure_reason`.
- The validated payload is persisted with the created task (and participates in the
  child task identity/dedupe). It never arrives via the submit API — only via task-out,
  preserving the station-to-station trust boundary.
- At run preparation, inputs with `source: upstream` take their file list from the task's
  stored payload instead of scanning category folders, and each file is symlink-staged
  into `<working_root>/input/` exactly like window-matched inputs — so manifests,
  fingerprints, the joborder `inputs:` block, and reprocessing semantics are unchanged.
- An `upstream` input must be `mandatory`, and must not declare `window_match`,
  `pattern`, `filename_pattern`, or a `rolling_folders` override (they are meaningless
  there). A task carrying an `upstream` input without a matching payload fails run
  preparation with a clear `failure_reason`.

## 6.7 Retiring and renaming stations

Stations are loaded once at daemon startup — from `storage.station_config_root`
or from every entry of `storage.station_config_roots` (see the multi-root docs
in section 5.7); adding or
renaming a station is done by creating/renaming its folder and restarting the daemon.
Because the store keeps every station it has ever seen, a renamed or deleted station
would otherwise stay listed forever ("ghost station").

A station excluded by its root's `include` filter is in the same position as a
renamed one: it never registers, so the startup drift warning below fires for it
if it has store rows from earlier runs, and it can be retired explicitly with
`veriproc station remove <id>`. If the filter is later widened to include it
again, the next startup un-retires it automatically — the same lifecycle as a
folder that comes back.

- Retired ≠ gone: `veriproc station remove <id>` marks all of the station's revision
  rows `retired_at`, hiding it from `station list`, the console, and the web console,
  while all historical tasks and runs stay queryable. `--purge` deletes the station's
  tasks, runs, and working roots first (same cascade as `task delete --cascade`).
- Renaming station A → B is: rename the folder, restart the daemon (B is loaded), then
  `veriproc station remove A`. No data migration of runs happens; old rows keep the old
  station id.
- The daemon logs a startup warning for every store-known, non-retired station whose
  folder is missing, pointing at `veriproc station remove <id>` / `veriproc station prune`.
  If the folder ever comes back, the next startup un-retires the station automatically.
- `veriproc station prune [--purge] [--yes]` retires every missing-folder station in one
  go, listing the candidates and asking for confirmation first.

## 6.8 Onboarding checklist

1. Create `storage.station_config_root/<station>/station.yaml`.
2. Declare `inputs[]` against existing `product_categories`; confirm the categories and
   `rolling_archives` exist in the instance config.
3. Choose `execution.mode` and provide the `executable` (co-locate scripts in the station
   directory).
4. Pick a `joborder.format` and the `include` fields your algorithm expects.
5. Declare `outputs[]`, with `publish` if outputs should land back in a rolling archive.
6. Declare `downstream[]` if the station feeds others.
7. Optionally declare `triggers[]` for time-based execution, then restart the daemon
   (stations are loaded at startup) and verify with `veriproc station list`.
