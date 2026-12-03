# Tasks

## 1. Executor wrapper: docker memory cap

- [x] 1.1 In `internal/executor/slurm.go` `renderWrapper()`, emit `--memory=<N>G` on the `docker run` line (between the container name and the mounts) when `effective.Mode` is `slurm-docker` and `effective.Resources.MemGB > 0`. Verify with a unit test in `internal/executor/slurm_test.go` that renders a `slurm-docker` wrapper with `MemGB: 80` and asserts the `--memory=80G` fragment appears in the docker run invocation.
- [x] 1.2 Assert no-cap behavior: extend the unit test to render a `slurm-docker` wrapper with `MemGB: 0` (and one with `MemGB` unset) and assert the rendered wrapper contains no `--memory` flag. Verify by grepping the rendered script for `--memory` and asserting absence.
- [x] 1.3 Assert source-of-truth equality: add a unit test asserting that for the same `JobDescription` with `MemGB > 0`, the `sbatch` args contain `--mem=<N>G` and the rendered wrapper's docker line contains `--memory=<N>G` with the identical value. Verify via `TestSlurmExecutor`-style rendering tests.
- [x] 1.4 Run the full executor test package (`go test ./internal/executor/...`) and confirm existing tests — including the existing `slurm-docker` fragment assertions in `slurm_test.go` (which use setups without `MemGB` and must keep passing unchanged) — are green.

## 2. Regression coverage: fail-loud container kill

- [x] 2.1 Add a wrapper-behavior test covering the capped-container OOM path: simulate a `docker run` that exits `137` (as happens when the cgroup OOM handler kills the container) and assert the wrapper propagates the exit code to the `.exit_code` marker (the existing EXIT-trap path). Verify with a unit test executing the rendered wrapper with a stub `docker` exiting `137` and checking the recorded exit code.

## 3. Documentation

- [x] 3.1 Update documentation for `execution.resources.mem_gb` (docs/docs coverage of station resources / slurm-docker execution) to state that in `slurm-docker` mode the value is enforced as the run container's hard Docker memory limit, and that omitting it leaves the container unlimited. Verify by building/running the docs checks used by the repo (`go test ./docs/...` or equivalent) and reviewing the rendered section.
