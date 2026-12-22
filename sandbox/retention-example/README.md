# Scoped retention example

This standalone sandbox example demonstrates opt-in, daemon-owned retention
without running any workload (both demo stations use the `stub` executor).
All runtime state is written under the git-ignored
`sandbox/data/retention-example/` directory.

- **Central working-root policy:** `14d` for all stations.
- **Station override:** `retDemo` expires after `7d`; `retKeep` sets
  `retention.enabled: false` and keeps its tasks forever.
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

In another shell, create one terminal task for each station:

```bash
export VERIPROC_API_URL=http://127.0.0.1:8099
./bin/veriproc submit --station retDemo --start 2025-07-03T11:00:00Z --end 2025-07-03T11:15:00Z
./bin/veriproc submit --station retKeep --start 2025-07-03T11:00:00Z --end 2025-07-03T11:15:00Z
```

To age the demo tasks/files for a live check, stop the daemon and backdate the
task rows plus some archive/orphan entries, e.g. with Python's `sqlite3`:

```python
import sqlite3, time
con = sqlite3.connect('sandbox/data/retention-example/veriproc.db')
old = time.time() - 30*86400
con.execute("UPDATE tasks SET created_at = datetime(?, 'unixepoch')", (old,))
con.commit()
```

Then create/age filesystem entries under
`sandbox/data/retention-example/rolling-archives/demo/` (old top-level files are
eligible; a young directory containing an old nested file is kept) and an old
unreferenced directory under `working-roots/`, restart the daemon, and run:

```bash
./bin/veriproc retention run --dry-run
./bin/veriproc retention run --dry-run --station retDemo
./bin/veriproc retention run --force
cat sandbox/data/retention-example/logs/retention.log
```

To exercise the glob overrides and `keep_last` floor, add top-level files such
as `*SRFMAP_AX*.tar` (30 days old: kept by the `400d` override period) and three
`*WATREF_AX*.tar` files aged 20/30/40 days (the newest two stay via
`keep_last: 2`, the oldest is removed). The dry-run report lists retained
entries under `archive_kept` with reason `keep_last`.

The dry run reports projected work without DB/FS mutations, cleanup intents, or
log writes. The real run removes `retDemo`'s task/run and working root plus the
old archive/orphan entries; `retKeep`'s task/run/root stays, and cleanup intents
are processed asynchronously by the daemon cleanup worker. Stop the daemon when
done.
