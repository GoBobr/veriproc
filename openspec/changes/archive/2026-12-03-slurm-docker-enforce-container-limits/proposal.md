# Proposal

## Why

In `slurm-docker`, the run container is launched by the host's dockerd outside the SLURM job cgroup, so scheduler-level resource requests (`sbatch --mem`, `--cpus-per-task`) size the allocation but never constrain the container at runtime. Live monitoring of e2e UOLFP runs proved this: a job requesting `mem_gb: 80` peaked at 91.9 GB (host OOM-hangs), and each Python worker spawned 48 OpenMP threads on a 24-CPU node despite requesting 24 CPUs. Hard runtime caps are needed for such workloads, but they must stay opt-in: many stations rely on resources being *sizing hints* (declaring the host share a job intends to consume), and a silent hard cap can kill jobs that legitimately burst above their request.

## What Changes

- Add an optional boolean to station `execution.resources`: **`enforce_container_limits`** (default `false`). When absent or `false`, behavior is exactly as before the container-memory change: resource keys feed `sbatch` only, and the container runs uncapped.
- When `enforce_container_limits: true` and `mem_gb > 0`: the wrapper passes `--memory=<mem_gb>G` to `docker run` (currently applied unconditionally — this change makes it conditional on the flag).
- When `enforce_container_limits: true` and `cpus_per_task > 0`: the wrapper passes `--cpus=<cpus_per_task>` to `docker run` (new).
- The flag merges like other resource keys: station `execution.resources` over instance executor defaults, frozen into the run's execution context.
- **BREAKING (unreleased)**: the unconditional `--memory` cap introduced in the `slurm-docker-container-memory` change (commit `92b06fd`, on `main` but not yet in a tagged release) becomes conditional. Deployments that want the cap must set `enforce_container_limits: true`.
- Documentation in `docs/docs/06-stations.md` and `07-executors.md` updated; unit tests cover flag on/off for both memory and CPU, and the CPU-quota enforcement path.

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `architecture`: the *SLURM wrapper contract* requirement changes — the container memory cap scenarios are gated on `enforce_container_limits`, and new scenarios cover the container CPU limit (`--cpus`) and the default sizing-only behavior for both resources. The *station configuration model* / executor-defaults merge requirement gains the new resources key.

## Impact

- `internal/executor/slurm.go`: `renderWrapper()` — emit `--memory`/`--cpus` only when `enforce_container_limits` is set and the respective value is positive; resources struct gains the bool.
- `internal/executor/slurm_test.go`: adapt existing memory-cap tests to the flag; add CPU-limit and flag-off tests.
- `openspec/specs/architecture/spec.md`: amend *SLURM wrapper contract* and the resources-merge requirement.
- `docs/docs/06-stations.md`, `docs/docs/07-executors.md`: document the new key, its default, and the sizing-vs-enforcement semantics.
- No changes to other executors (`local`, `stub`, `slurm-native`): the flag is only meaningful for `slurm-docker` and is ignored elsewhere.
- e2e station configs: `09-ghg-uolfp` should set `enforce_container_limits: true` to activate the caps (deployment concern, not part of this change).
