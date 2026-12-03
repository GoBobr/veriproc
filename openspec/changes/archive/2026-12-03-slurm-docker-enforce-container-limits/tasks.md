# Tasks

- [x] 1. Add `enforce_container_limits` to the resource model
  - [x] 1.1 `internal/stations/loader.go`: add `EnforceContainerLimits *bool` (`yaml:"enforce_container_limits,omitempty"`) to station `ResourceRequest`; extend the empty-resources check and validation (reject non-boolean values, follow the existing negative-value guard pattern)
  - [x] 1.2 `internal/config/config.go`: add the `*bool` key to the instance executor defaults resources struct, normalized in validation
  - [x] 1.3 `internal/executor/executor.go`: add `EnforceContainerLimits bool` to the frozen `ResourceRequest`
  - [x] 1.4 `internal/executor/slurm.go::effective()`: merge station non-nil over instance non-nil, default `false`; surface the frozen value wherever exec context is materialized (follow existing `MemGB` plumbing, e.g. `internal/runs/service.go`)

- [x] 2. Gate and extend wrapper rendering in `internal/executor/slurm.go::renderWrapper()`
  - [x] 2.1 Wrap the existing `--memory=<mem_gb>G` emission in `if effective.Resources.EnforceContainerLimits`
  - [x] 2.2 Add `--cpus=<cpus_per_task>` emission (same gate, `CPUsPerTask > 0`), placed adjacent to `--memory`, before the image reference
  - [x] 2.3 Keep `sbatchArgs()` unchanged (zero values already skipped there)

- [x] 3. Unit tests in `internal/executor/slurm_test.go`
  - [x] 3.1 Update the existing memory-cap tests to set `enforce_container_limits: true` in fixtures (`--memory=80G` present/ordered; OOM exit-137 propagation unchanged)
  - [x] 3.2 New: flag absent and flag `false` → no `--memory` and no `--cpus` in `docker run`, while `sbatch --mem=80G --cpus-per-task=24` still present (sizing-only regression guard)
  - [x] 3.3 New: flag `true` + `cpus_per_task: 24` → `--cpus=24` present and ordered before image; `sbatch` mapping equality
  - [x] 3.4 New: flag `true`, `cpus_per_task` unset → no `--cpus` on `docker run`
  - [x] 3.5 New: merge semantics — instance default `true` + station `false` → no limits; station `true` + instance absent → limits applied
  - [x] 3.6 Station loader tests: parse `enforce_container_limits` (true/false/absent) from `station.yaml` fixtures

- [x] 4. Documentation
  - [x] 4.1 `docs/docs/06-stations.md`: resources table row for `enforce_container_limits` (default `false`; sizing vs enforcement semantics)
  - [x] 4.2 `docs/docs/07-executors.md`: generalize "Container memory enforcement in slurm-docker" → "Container resource enforcement"; document `--cpus` CFS-quota semantics, the opt-in flag rationale, and shared-node implications

- [x] 5. Run full test suite (`go test ./...`) and ensure existing tests pass; update `docs_test.go` if it asserts on documented keys
