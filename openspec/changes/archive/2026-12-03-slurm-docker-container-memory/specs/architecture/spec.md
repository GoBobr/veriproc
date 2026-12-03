# Spec Delta

## Purpose

Introduce runtime enforcement of a run's effective `mem_gb` resource declaration as a
Docker container memory cap in `slurm-docker` executions, so that overconsuming
workloads fail their run loudly inside the container instead of invoking the host OOM
killer and silently deadlocking.

## MODIFIED Requirements

### Requirement: SLURM wrapper contract

The SLURM wrapper MUST create or verify the working-root subdirectories it owns,
including `logs/` and `output/`, without deleting prepared inputs, manifests, joborders,
or user-visible audit files.

#### Scenario: Exit-code marker on failure
- **GIVEN** a station process that fails with a non-zero exit
- **WHEN** the wrapper finishes
- **THEN** the exit code is recorded in the `.exit_code` marker

#### Scenario: Prepared files preserved
- **GIVEN** a wrapper run on an allocated node
- **WHEN** working-root subdirectories are created or verified
- **THEN** prepared inputs, manifests, joborders, and user-visible audit files are not deleted

#### Scenario: Container memory cap applied
- **GIVEN** a `slurm-docker` run whose effective `execution.resources.mem_gb` is greater than zero
- **WHEN** the wrapper starts the run container on the compute node
- **THEN** the `docker run` invocation includes a hard memory cap of `mem_gb` gigabytes, using the same merged value that produced the `sbatch --mem` option

#### Scenario: No memory cap without mem_gb
- **GIVEN** a `slurm-docker` run whose effective `mem_gb` is absent or zero (unlimited)
- **WHEN** the wrapper starts the run container
- **THEN** no container memory limit is set and the container memory ceiling remains unlimited

#### Scenario: Container exceeding its memory cap
- **GIVEN** a capped `slurm-docker` container whose workload exceeds the memory cap
- **WHEN** the container is terminated by the cgroup OOM handler
- **THEN** the `docker run` invocation exits non-zero, the wrapper records that exit code in the exit-code marker, and the run transitions to a failed state rather than hanging

**Additional normative rules for this requirement:**

It MUST redirect the station process stdout to `logs/run_out.log` and stderr to
`logs/run_err.log`, and SHOULD write scheduler-wrapper diagnostics to separate
files such as `logs/exec-slurm-<scheduler-id>.out.log` and
`logs/exec-slurm-<scheduler-id>.err.log` when available.
The wrapper MUST write the station process exit code to an exit-code marker under
the working root (for example `.exit_code`) even when the process fails.
Signal handlers SHOULD translate scheduler termination signals into conventional
process exit codes such as `143` for SIGTERM and `130` for SIGINT when the underlying
process does not provide a clearer code.

For `slurm-docker`, the wrapper MUST generate a stable container name from the run
or scheduler identity, pass the same VeriProc runtime environment into the container,
bind every required shared root, run as the configured user mapping when provided,
and stop the container on SIGTERM or SIGINT when Docker is still running. Docker
image, mounts, and user mapping are configuration, not station command arguments,
and MUST be recorded or reconstructible from the frozen station revision and effective
executor settings.

In `slurm-docker` mode, a run's effective memory resource declaration (station
`execution.resources.mem_gb` merged over instance executor defaults, identical to
the value mapped to `sbatch --mem`) MUST also be applied as the run container's hard
Docker memory limit. When the effective value is absent or zero, no container memory
limit SHALL be applied, preserving unlimited-container behavior. The container
memory limit is derived configuration, not a station command argument, and MUST be
reconstructible from the frozen station revision and effective executor settings.
