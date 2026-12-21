#!/usr/bin/env bash
# Scheduled watcher example: records trigger provenance and writes a
# task-out.yaml descriptor that routes one statA task over the sandbox fixture.
set -euo pipefail

: "${VERIPROC_WORKING_ROOT:?}"
: "${VERIPROC_RUN_DIR:?}"
: "${VERIPROC_WINDOW_START:?}"
: "${VERIPROC_WINDOW_END:?}"

DOWN_START="${1:-2025-07-03T11:09:30Z}"
DOWN_END="${2:-2025-07-03T11:10:30Z}"

# Demonstrate ordinary file operations in the run directory.
cat > "${VERIPROC_RUN_DIR}/trigger-observation.txt" <<OBS
trigger_id=${VERIPROC_TRIGGER_ID:-}
trigger_slot=${VERIPROC_TRIGGER_SLOT:-}
window_start=${VERIPROC_WINDOW_START}
window_end=${VERIPROC_WINDOW_END}
watcher_mode=${WATCHER_MODE:-manual}
OBS

# A fixed downstream key/window keeps repeated scheduled runs idempotent.
cat > "${VERIPROC_WORKING_ROOT}/task-out.yaml" <<YAML
schema_version: veriproc.task-out/v1
downstream:
  - key: sandbox-fixture
    station_id: statA
    window:
      start: "${DOWN_START}"
      end: "${DOWN_END}"
YAML

echo "statSched: slot=${VERIPROC_TRIGGER_SLOT:-manual} wrote task-out.yaml for ${DOWN_START}..${DOWN_END}"
