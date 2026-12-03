# Spec Delta

## Purpose

Existing capability. Amending the SLURM wrapper contract so container-level
resource enforcement (`--memory`, `--cpus`) is opt-in per station.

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

#### Scenario: Resource enforcement flag not set
- **GIVEN** a `slurm-docker` run whose effective `execution.resources.enforce_container_limits` is absent or `false`
- **WHEN** the wrapper starts the run container on the compute node
- **THEN** the `docker run` invocation sets neither a container memory limit nor a container CPU limit, and resource declarations feed `sbatch` sizing options only (`--mem`, `--cpus-per-task`)

#### Scenario: Resource enforcement flag set without resources
- **GIVEN** a `slurm-docker` run whose effective `enforce_container_limits` is `true` and whose effective `mem_gb` and `cpus_per_task` are absent or zero
- **WHEN** the wrapper starts the run container
- **THEN** no container memory or CPU limit is set for the resource that is absent or zero, and the container keeps an unlimited ceiling for that resource

#### Scenario: Container memory cap applied
- **GIVEN** a `slurm-docker` run whose effective `enforce_container_limits` is `true` and whose effective `execution.resources.mem_gb` is greater than zero
- **WHEN** the wrapper starts the run container on the compute node
- **THEN** the `docker run` invocation includes a hard memory cap of `mem_gb` gigabytes, using the same merged value that produced the `sbatch --mem` option

#### Scenario: Container CPU limit applied
- **GIVEN** a `slurm-docker` run whose effective `enforce_container_limits` is `true` and whose effective `execution.resources.cpus_per_task` is greater than zero
- **WHEN** the wrapper starts the run container on the compute node
- **THEN** the `docker run` invocation includes a hard CPU limit of `cpus_per_task` CPUs, using the same merged value that produced the `sbatch --cpus-per-task` option

#### Scenario: No memory cap without mem_gb
- **GIVEN** a `slurm-docker` run with `enforce_container_limits` enabled whose effective `mem_gb` is absent or zero (unlimited)
- **WHEN** the wrapper starts the run container
- **THEN** no container memory limit is set and the container memory ceiling remains unlimited

#### Scenario: Container exceeding its memory cap
- **GIVEN** a capped `slurm-docker` container whose workload exceeds the memory cap
- **WHEN** the container is terminated by the cgroup OOM handler
- **THEN** the `docker run` invocation exits non-zero, the wrapper records that exit code in the exit-code marker, and the run transitions to a failed state rather than hanging

#### Scenario: CPU throttling under enforcement
- **GIVEN** a `slurm-docker` container with a CPU limit of 12 CPUs whose workload spawns more than 12 busy threads
- **WHEN** the container runs
- **THEN** the container's CPU usage is capped at the configured limit (scheduler throttling) and the wrapper's exit-code behavior is unaffected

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

In `slurm-docker` mode, the interpretation of resource declarations is controlled by
the effective `execution.resources.enforce_container_limits` flag (a station
`execution.resources` key merged over instance executor defaults identically to
other resource keys, defaulting to `false` when absent):

- When the flag is absent or `false`, resource declarations (`mem_gb`,
  `cpus_per_task`) are sizing hints for the scheduler only: they feed `sbatch`
  options (`--mem`, `--cpus-per-task`) and MUST NOT produce any `docker run`
  runtime limit. This preserves the historical behavior in which the container
  runs uncapped and jobs may burst above their requested share.
- When the flag is `true` and an effective resource value is greater than zero,
  that value MUST also be applied as the run container's hard Docker limit
  (`--memory=<mem_gb>G`, `--cpus=<cpus_per_task>`), using the same merged values
  that produced the corresponding `sbatch` options. When the effective value is
  absent or zero, no limit SHALL be applied for that resource.

Container limits are derived configuration, not station command arguments, and MUST
be reconstructible from the frozen station revision and effective executor settings.
