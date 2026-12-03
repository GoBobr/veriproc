# Proposal

## Why

In `slurm-docker` mode, a run's station-declared `mem_gb` is only forwarded to `sbatch --mem=<N>G`. On deployments where SLURM's cgroup RAM constraint is disabled and because the container is created by the host dockerd (outside the SLURM job cgroup), the running container has **no runtime memory cap** at all. An overconsuming workload can then trigger the host-wide OOM killer, which SIGKILLs individual container processes; scientific workloads (e.g. multiprocessing pools) can deadlock silently while the run stays "running" forever. This was observed in production: UOLFP runs peaked at 126–133 GB on a 125 GiB node and hung indefinitely after the kernel killed pool workers.

## What Changes

- The `slurm-docker` executor wrapper SHALL pass `docker run --memory=<N>G` whenever an effective `mem_gb` greater than zero is resolved for the run (from station `execution.resources.mem_gb` merged over instance executor defaults, exactly like the existing `sbatch --mem` handling).
- When `mem_gb` is absent (or zero, i.e. "max"/unlimited), the `--memory` flag SHALL be omitted and the container remains unlimited — preserving current behavior.
- With a cap in place, memory overconsumption now fails loudly inside the container (docker applies the cgroup limit and the OOM kill is charged to the container scope, terminating `docker run` with a non-zero exit code, e.g. 137) instead of silently killing arbitrary host processes and hanging the run.
- Walltime, CPUs, sbatch args, container handling, and all existing lifecycle behavior are unchanged.

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `architecture`: the "SLURM wrapper contract" requirement gains slurm-docker container memory cap behavior: effective `mem_gb > 0` must materialize as a `docker run --memory` hard cap matching the value used for `sbatch --mem`, while absent/zero `mem_gb` must leave the container unlimited.

## Impact

- **Executor layer** (`internal/executor/slurm.go`): `renderWrapper` docker-run argument construction; no new configuration keys, no schema changes.
- **No REST API, CLI, or console changes** — behavior is entirely within the executor wrapper.
- **Station config**: no changes required; existing `execution.resources.mem_gb` (integer GB, already validated ≥ 0) gains runtime enforcement in `slurm-docker` mode. Deployments that relied on the cap being unenforced will see containers terminated (failing the run) when they exceed `mem_gb` — an intended fail-loud correction, not a breaking API change.
- **Tests**: `internal/executor/slurm_test.go` wrapper-rendering assertions.
