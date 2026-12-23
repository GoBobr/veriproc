# Scoped retention example

This standalone sandbox example demonstrates opt-in, daemon-owned retention
without running any workload (both demo stations use the `stub` executor).
All runtime state is written under the git-ignored
`sandbox/data/retention-example/` directory.

- **Central working-root policy:** `14d` for all stations.
- **Per-station central overrides:** `retention.working_roots.overrides` uses a
  list keyed by `station_id`.
  - `retDemo`: central override `period: 5d`, `keep_last: 2`. This overrides
    `retDemo`'s station.yaml `retention.period: 7d`; the newest two eligible
    terminal tasks stay even when expired.
  - `retKeep`: central override `period: 1d`, `keep_last: 1`, but its
    station.yaml `retention.enabled: false` still opts out completely.
  - `retKeep` also demonstrates that station opt-out wins over central
    overrides; stations without an override fall back to station.yaml period,
    then the central `14d` period.
- **Rolling archive policy:** `demo-ra` opts in with `basis: mtime` and `14d`.
  It also demonstrates filename-glob `overrides`: `*SRFMAP_AX*` gets a `400d`
  period and `keep_last: 1`, while `*WATREF_AX*` keeps the newest two matching
  entries regardless of age. Unmatched entries use the top-level `14d` policy
  with no floor. `legacy-aux` keeps a legacy scalar `retention: keep-fixtures`
  label and is treated as a no-op.
- **Scheduler staged rollout:** `scheduler_enabled: false` keeps automatic
  sweeps off while `veriproc retention run` remains available; the schedule is
  still validated.

## Run it

From the repository root:

```bash
go build -o ./bin/veriprocd ./cmd/veriprocd
go build -o ./bin/veriproc  ./cmd/veriproc

rm -rf sandbox/data/retention-example
mkdir -p sandbox/data/retention-example/{working-roots,rolling-archives/demo,rolling-archives/legacy,logs}

./bin/veriprocd --config sandbox/retention-example/instance.yaml &
```

In another shell, create tasks for the demo stations:

```bash
export VERIPROC_API_URL=http://127.0.0.1:8099
./bin/veriproc submit --station retDemo --start 2025-07-01T10:00:00Z --end 2025-07-01T10:15:00Z
./bin/veriproc submit --station retDemo --start 2025-07-02T10:00:00Z --end 2025-07-02T10:15:00Z
./bin/veriproc submit --station retDemo --start 2025-07-03T10:00:00Z --end 2025-07-03T10:15:00Z
./bin/veriproc submit --station retDemo --start 2025-07-04T10:00:00Z --end 2025-07-04T10:15:00Z
./bin/veriproc submit --station retKeep --start 2025-07-03T11:00:00Z --end 2025-07-03T11:15:00Z
```

The stub executor completes the tasks; stop the daemon and backdate the task
rows plus some archive/orphan entries, e.g. with Python's `sqlite3`:

```python
import sqlite3, time
con = sqlite3.connect('sandbox/data/retention-example/veriproc.db')
now = time.time()
demo = [r[0] for r in con.execute(
    "SELECT task_id FROM tasks WHERE destination_station_id='retDemo' ORDER BY task_id"
)]
for task_id, days in zip(demo, [6, 8, 10, 12]):
    con.execute("UPDATE tasks SET created_at = datetime(?, 'unixepoch') WHERE task_id = ?",
                (now - days * 86400, task_id))
con.execute(
    "UPDATE tasks SET created_at = datetime(?, 'unixepoch') WHERE destination_station_id='retKeep'",
    (now - 30 * 86400,),
)
con.commit()
```

Then create/age filesystem entries under
`sandbox/data/retention-example/rolling-archives/demo/` (old top-level files are
eligible; a young directory containing an old nested file is kept) and old
unreferenced directories under `working-roots/`. Restart the daemon and run:

```bash
./bin/veriproc retention run --dry-run
./bin/veriproc retention run --dry-run --station retDemo
./bin/veriproc retention run --force
cat sandbox/data/retention-example/logs/retention.log
```

Expected working-root behavior:

- `retDemo` uses the central override period `5d` (not station.yaml `7d` or
  central `14d`). The two newest tasks aged 6d and 8d are retained by
  `keep_last: 2` and appear under `skipped` with reason `keep_last`; the two
  older tasks aged 10d and 12d are removed with their runs and working roots.
- `retKeep` remains untouched because `retention.enabled: false` wins over its
  central override.
- An unreferenced orphan directory aged 30d is removed using the central `14d`
  period; a 5d orphan would remain because orphan sweeping ignores station
  overrides.

To exercise the glob overrides and archive `keep_last` floor, add top-level
files such as `*SRFMAP_AX*.tar` (30 days old: kept by the `400d` override
period) and three `*WATREF_AX*.tar` files aged 20/30/40 days (the newest two
stay via `keep_last: 2`, the oldest is removed). The dry-run report lists
retained archive entries under `archive_kept` with reason `keep_last`.

The dry run reports projected work without DB/FS mutations, cleanup intents, or
log writes. The real run removes `retDemo`'s two oldest tasks/runs/roots plus the
old archive/orphan entries, while `retKeep` and `retDemo`'s two newest tasks stay;
cleanup intents are processed asynchronously by the daemon cleanup worker. Stop
the daemon when done.
