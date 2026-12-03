# Design

## Context

See `proposal.md - Why` for the production incident that motivates this change.

Today, `internal/executor/slurm.go` maps the run's effective memory declaration
(`execution.resources.mem_gb`, station value merged over instance executor
defaults in `effective()`) only to `sbatch --mem=<N>G`
(`sbatchArgs()`). The wrapper rendered by `renderWrapper()` builds the
`docker run --rm` command from `effective.Container` (image, mounts, user,
entrypoint) and never passes any memory-related flag, so the container created
by the host dockerd — which sits *outside* the SLURM job cgroup — runs with
`memory.max = max` even on deployments where SLURM's own RAM constraint is
disabled.

## Goals / Non-Goals

**Goals**

- Make the effective `mem_gb` a real runtime cap in `slurm-docker` mode, using
  the exact value already computed for `sbatch --mem`.
- Preserve today's behavior byte-for-byte when `mem_gb` is absent/zero: no
  `--memory` flag, unlimited container.
- Fail loudly: a container killed by its cgroup OOM handler must terminate the
  `docker run` invocation with a non-zero exit so the wrapper records it and
  the run fails instead of hanging.

**Non-Goals**

- New station or instance configuration keys (no `container.memory`, no
  separate docker limit knob) — one source of truth: `mem_gb`.
- Swap policy tuning (`--memory-swap`, `--memory-reservation`), CPU limits, or
  `--cgroup-parent` changes.
- Changes to `slurm-native`, `local`, or `stub` modes.
- Detection/mitigation of workload-internal deadlocks (e.g. Python pool
  hangs); the cap only guarantees the run fails instead of hanging.

## Decisions

### 1. Pass `--memory=<N>G` on the `docker run` line in `renderWrapper()`

Reuse `effective.Resources.MemGB` that `effective()` already resolves (station
override over instance default) and that `sbatchArgs()` already maps to
`--mem=<N>G`. In the `SlurmDocker` branch of `renderWrapper()`, emit
`--memory=<N>G` between the name and the mounts when `MemGB > 0`.

- *Why*: zero new configuration surface; the scheduler's accounting value and
  the container's runtime cap can never diverge; the frozen station revision
  already records the value, satisfying the "reconstructible" normative rule.
- *Alternatives considered*:
  - **`--cgroup-parent` into the SLURM job cgroup** — rejected: relies on the
    site enabling the SLURM cgroup RAM constraint (currently off here), harder
    to reason about with host dockerd, and provides no independent cap.
  - **New `container.mem_gb` station key** — rejected: two knobs for one
    concept invites drift between `sbatch --mem` and the actual cap.

### 2. Cap only, no swap pinning

Only `--memory` is passed. Docker's default is then `memory-swap = 2 × memory`,
i.e. the container may use up to `mem_gb` of swap in addition to RAM — the
observed incident showed real swap usage (~1.4 GB per worker), so allowing some
swap matches historical workload behavior and avoids premature kills.

- *Alternatives considered*: `--memory-swap = memory` (zero swap, hard cap at
  exactly `mem_gb`) — rejected as default because it changes behavior more
  aggressively than necessary; can be revisited per-station later via station
  `slurm.extra_args`-style escaping if a strict cap is ever needed.

### 3. Banner logging unchanged shape

The wrapper banner already echoes `mem_mb: ${SLURM_MEM_PER_NODE:-N/A}`. No new
banner line is added; the cap is discoverable from the rendered wrapper script
stored in the working root (`.veriproc/slurm-wrapper.sh`), which is the
authoritative record.

## Risks / Trade-offs

- [Workloads that legitimately exceed `mem_gb` now fail instead of oversubscribing
  the node] → Intended fail-loud correction. Operators who see unexpected OOM
  failures must raise `mem_gb` for that station — the value then also raises
  the `sbatch --mem` request, which was already supposed to reflect the
  requirement.
- [Small docker image / runtime configurations that ignore `--memory` on some
  CSI runtimes] → `docker run` errors at start-up with a clear message and the
  run fails; acceptable and observable.
- [Existing deployments with `mem_gb` set that relied on the soft behavior] →
  Rollback is a single reverted release; the flag is only emitted when a
  non-zero `mem_gb` already exists, so stations can also opt out per-station by
  removing `mem_gb` (also removing the sbatch request).

## Migration Plan

1. Implement, test, and release as a normal veriproc version.
2. No configuration migration: station configs are untouched.
3. Rollback: redeploy previous image; nothing persisted references the cap
   (the rendered wrapper is per-run and regenerated for every dispatch).

## Open Questions

(none)
