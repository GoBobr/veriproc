# Design

## Context

The `slurm-docker-container-memory` change (commit `92b06fd`, unreleased) added an
unconditional `--memory=<mem_gb>G` to the `docker run` rendered by the SLURM wrapper.
Live monitoring of e2e UOLFP runs showed the missing piece on the CPU side: containers
spawn one thread per host CPU (48 threads / worker on a 24-CPU node) because nothing
constrains the container, and `sbatch --cpus-per-task` never reaches it. At the same
time, e2e deployments rely on `mem_gb`/`cpus_per_task` as **allocation sizing** for
co-scheduled jobs on shared nodes, not as hard runtime ceilings — jobs are expected
to burst above their request when the node has headroom. A silent hard cap would
change that contract and could kill legitimately bursting workloads.

Decision: make container-level enforcement **explicit and opt-in** with a single
per-station switch, and let that switch govern both resources.

## Naming

Chosen key: `enforce_container_limits` (boolean, under `execution.resources`).

Alternatives considered:
- `enforce_runtime_limits` — accurate but "runtime" is overloaded (job runtime vs runtime enforcement).
- `hard_limits` / `strict_limits` — do not say *what* is limited.
- `container_limits: {cpu: …, memory: …}` — a new sub-object duplicating the values we already have in `mem_gb`/`cpus_per_task`; rejected because the whole point is reusing the *same merged values* that feed `sbatch`, guaranteeing they can never disagree.
- `enforce_container_limits` reads as "enforce on the container the limits already declared" — closest to the intent, and pairs naturally with the existing `enforce_*` phrasing.

Default: **`false`** (absent = historical sizing-only behavior). This is a
**spec amendment of unreleased behavior**: the unconditional `--memory` cap from
`92b06fd` becomes conditional. No tagged release contains the unconditional
behavior, so no released deployment can regress.

## Changes

### 1. Resource model (`internal/executor/executor.go`)

`ResourceRequest` gains `EnforceContainerLimits bool` — the *frozen* value consumed
by the wrapper. It is produced by `effective()` (station `execution.resources` over
instance executor defaults):

- Station config (`internal/stations/loader.go::ResourceRequest`) and instance
  defaults (`internal/config/config.go`) declare the key as `*bool` with
  `omitempty`: `nil` = key absent, so an explicit station-level `false` can
  override an instance-level `true` (plain `bool` could not distinguish absent
  from `false`, breaking station-over-instance override in one direction).
- Merge rule: station non-nil wins; otherwise instance non-nil; otherwise `false`.
- Station config validation (`loader.go`): accept the new key; reject non-boolean
  values via the normal YAML decode path. Other executors (`local`, `stub`,
  `slurm-native`) ignore the flag.

### 2. Wrapper rendering (`internal/executor/slurm.go`, `renderWrapper()`)

Current behavior (to be changed):

```go
if effective.Resources.MemGB > 0 {
        b.WriteString("  --memory=" + ...)
}
```

New behavior — one gate, two independent emissions:

```go
if effective.Resources.EnforceContainerLimits {
        if effective.Resources.MemGB > 0 {
                b.WriteString("  --memory=<mem_gb>G \\\n")
        }
        if effective.Resources.CPUsPerTask > 0 {
                b.WriteString("  --cpus=<cpus_per_task> \\\n")
        }
}
```

Both flags are emitted adjacent to the existing `--name` line, before the image,
keeping argument order stable and testable. Zero/absent values inside an enabled
station still produce no flag for that resource (unlimited), mirroring the
`sbatch` mapping in `sbatchArgs()` which already skips zero values.

Docker semantics: `--memory=<N>G` is the hard cgroup ceiling (existing, verified
live: exit 137/OOM-kill at exactly the cap); `--cpus=<N>` is a CFS quota — the
container sees all host CPUs but total CPU time is throttled to N CPUs. Threads
still spawn (e.g. OpenMP still creates its pool), but they cannot consume more
than N CPUs of aggregate compute. This is the correct primitive for "12 pool
workers ≈ 12 cores" sizing without needing env-var cooperation from the image.

### 3. Tests (`internal/executor/slurm_test.go`)

Adapt the three existing tests (now asserted with `enforce_container_limits: true`
in the fixture) and add:
- flag absent/unset → no `--memory`, no `--cpus`, `sbatch` options unchanged
  (regression guard for the sizing-only contract);
- flag true + cpus → `--cpus=24` present and ordered before image, and
  `sbatch --cpus-per-task=24` equality;
- flag true + cpus unset → no `--cpus` on `docker run` while `sbatch` maps nothing;
- merge: instance default `true` with station `false` → no limits (merge semantics).

### 4. Documentation

`docs/docs/06-stations.md`: new key row in the resources table — semantics of
sizing vs enforcement, default `false`.
`docs/docs/07-executors.md`: extend the "Container memory enforcement in
slurm-docker" section to "Container resource enforcement", covering `--cpus`,
CFS-quota semantics, and the opt-in flag rationale (host dockerd outside the job
cgroup).

## Compatibility

- Stations that do not set the flag: byte-identical wrapper output to pre-`92b06fd`
  behavior (no `--memory`, no `--cpus`).
- Stations that set the flag: get both caps where values > 0. The UOLFP e2e station
  (`mem_gb: 80`, `cpus_per_task: 24`) caps the container at 80 GB / 24 CPUs —
  the exact remediation for the observed OOM and thread-oversubscription behavior.
- The `enforce_container_limits` key is accepted by the station config validation
  (add to allowed keys) and surfaced through the API/exec-context as derived
  configuration.

## Risks

- CFS throttling adds scheduling latency under contention; for pipeline workloads
  this is negligible relative to hard OOM-kill protection.
- `--cpus` does not *pin* to specific cores (no cpuset); a bursting job still
  competes for cache with co-tenants. Pinning would require `--cpuset-cpus` and
  knowledge of the allocated cpuset inside the job cgroup — out of scope (the
  container is outside the job cgroup, so the job's cpuset `SLURM_CPU_BIND` info
  is not directly usable).
