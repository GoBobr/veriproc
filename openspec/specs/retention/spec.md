# retention Specification

## Purpose

Provides opt-in, centrally scheduled retention policies that remove expired
task/run control-plane records and working-root directories per station, and
expire explicitly opted-in rolling-archive entries without corrupting durable
metadata or performing filesystem deletion inline in policy code.

## Requirements

### Requirement: Retention policy activation
Instance config MAY declare an optional `retention` block. With no policy
configured the daemon MUST keep all data and create no retention log files.
Legacy scalar rolling-archive labels MUST be accepted as non-enforcing no-op
labels. With scheduler enabled, active policy requires central `schedule`;
a present schedule MUST validate even when `scheduler_enabled: false`.
Disabling scheduler MUST stop automatic sweeps while keeping policies available
to on-demand CLI/API sweeps.

#### Scenario: Absent policy keeps all data
- **GIVEN** an instance configuration with no `retention` block and no station
  or rolling-archive retention settings
- **WHEN** the daemon starts and runs maintenance
- **THEN** no tasks, runs, working roots, archive entries, cleanup intents, or
  retention log files are created or removed

#### Scenario: Legacy scalar archive label is a no-op
- **GIVEN** a rolling archive configured with scalar `retention: keep-fixtures`
- **WHEN** the instance configuration is validated and retention runs
- **THEN** validation succeeds and the archive is treated as having no active
  retention policy

#### Scenario: Active policy requires central schedule
- **GIVEN** a station retention override or structured rolling-archive retention
  policy is configured but central `retention.schedule` is absent
- **WHEN** the daemon validates configuration
- **THEN** startup validation fails with a diagnostic naming the missing
  central schedule

#### Scenario: Disabled working-root scope keeps data
- **GIVEN** central `retention.working_roots.enabled: false` with old terminal
  tasks and working roots
- **WHEN** a retention sweep runs
- **THEN** working-root tasks, runs, and directories remain untouched

#### Scenario: Scheduler deactivation keeps manual retention available
- **GIVEN** retention policies configured with `scheduler_enabled: false` and
  schedule either present or absent
- **WHEN** the daemon starts and an authorized on-demand sweep is requested
- **THEN** no automatic scheduled sweep runs, while the on-demand sweep still
  evaluates the configured policies

### Requirement: Retention duration validation
Retention periods MUST be positive durations accepting Go duration syntax,
ISO-8601 PT durations, and day-suffixed durations such as `14d`. Invalid
durations MUST reject central, station, or rolling-archive retention
configuration with a diagnostic identifying the invalid field.

#### Scenario: Invalid period rejected
- **GIVEN** a central, station, or rolling-archive retention period that is
  zero, negative, or unparseable
- **WHEN** configuration validation runs
- **THEN** validation fails and identifies the invalid period

#### Scenario: Day-suffixed period accepted
- **GIVEN** a valid retention policy using `period: 14d`
- **WHEN** configuration validation runs
- **THEN** validation succeeds and the effective duration is fourteen days

### Requirement: Per-station retention override
A station definition MAY declare a `retention` block that overrides the central
working-root period for tasks destined for that station and MAY set
`enabled: false` to keep that station's tasks. Without an override, the central
period MUST apply. Station retention settings MUST be validated and included in
the station configuration view.

#### Scenario: Station period override applies
- **GIVEN** a central working-root period of 336h and station `fast` declaring
  `retention.period: 24h` with an old terminal task created 48 hours ago
- **WHEN** retention runs
- **THEN** the task is removed using the 24-hour effective period

#### Scenario: Station opt-out keeps tasks
- **GIVEN** central working-root retention enabled and station `keep` declaring
  `retention.enabled: false` with very old terminal tasks
- **WHEN** retention runs
- **THEN** no task, run, or working root destined for `keep` is removed

#### Scenario: Default station uses central period
- **GIVEN** a station without a `retention` block and central working-root
  period 336h
- **WHEN** retention evaluates terminal tasks destined for that station
- **THEN** tasks older than 336h are selected and newer tasks are kept

### Requirement: Rolling archive retention policy
Each rolling archive MUST opt in individually through a structured
`rolling_archives.<id>.retention` policy; no global rolling-archive default
exists. Only archives with `mode: read_write` MAY have an active retention
policy, and an active policy on a `read_only` archive MUST fail validation.
Setting `enabled: false` MUST keep the archive's entries untouched.

#### Scenario: Explicit archive policy enables cleanup
- **GIVEN** a `read_write` archive with structured retention `period: 30d`
- **WHEN** retention runs
- **THEN** only that archive's entries older than the period are eligible for
  removal

#### Scenario: Unconfigured archive is untouched
- **GIVEN** two rolling archives where only one declares a structured retention
  policy
- **WHEN** retention runs
- **THEN** entries in the archive without a policy remain untouched

#### Scenario: Read-only archive policy rejected
- **GIVEN** a rolling archive with `mode: read_only` and an active structured
  retention policy
- **WHEN** configuration validation runs
- **THEN** validation fails with a diagnostic that read-only archives cannot
  have retention

#### Scenario: Disabled archive policy keeps entries
- **GIVEN** a configured archive retention policy with `enabled: false`
- **WHEN** a retention sweep runs
- **THEN** archive entries remain untouched

### Requirement: Retention scheduler loop
The daemon MUST run retention maintenance on the central cron schedule without
creating a synthetic task or run and without requiring HTTP calls or an operator
token. A failure in one scope or item MUST NOT prevent evaluation of other
configured scopes or items, and errors MUST be reported. A sweep with no enabled
scope MUST be a no-op.

#### Scenario: Scheduled sweep executes enabled scopes
- **GIVEN** central retention enabled with both working-root and archive scopes
- **WHEN** the central schedule slot becomes due
- **THEN** the daemon evaluates both scopes in one sweep

#### Scenario: No synthetic retention task created
- **GIVEN** central retention enabled with an archive scope
- **WHEN** a retention sweep completes
- **THEN** no task or run is inserted for the retention sweep itself

#### Scenario: Scope failure is isolated
- **GIVEN** one opted-in archive whose root cannot be read and another valid
  working-root scope
- **WHEN** retention runs
- **THEN** the archive error is reported and the working-root scope still runs

#### Scenario: Sweep with no enabled scope is a no-op
- **GIVEN** central retention declared with a schedule but all scopes disabled
  or absent
- **WHEN** the scheduled slot becomes due
- **THEN** no tasks, intents, filesystem entries, or errors are produced

### Requirement: Working-root task retention
Working-root retention MUST select only terminal tasks created before the
effective station cutoff, skip active tasks, and purge selected tasks together
with their runs, dependent rows, and working roots. It MUST NOT cascade into
descendants whose own period has not expired, though nullable references MAY be
nullified. Unreferenced working-root directories older than the central cutoff
MUST be swept. Watcher state outside `working_root_base` MUST NOT be modified.

#### Scenario: Old terminal task removed with runs and root
- **GIVEN** a terminal task older than its station's effective period with one
  run and working root
- **WHEN** retention runs
- **THEN** the task, its run and dependent rows, and its working root are removed

#### Scenario: Active task skipped
- **GIVEN** a task older than its station's cutoff whose run is still active
- **WHEN** retention runs
- **THEN** the task, runs, and working root remain and the skip is reported

#### Scenario: Unexpired child preserved
- **GIVEN** an expired parent task in a station with a short period and a child
  task in a station with a longer period that has not expired
- **WHEN** retention purges the parent
- **THEN** the child task and its runs and working roots remain intact

#### Scenario: Orphan working root removed
- **GIVEN** an unreferenced top-level directory under `working_root_base` whose
  age exceeds the central working-root cutoff
- **WHEN** orphan sweeping runs
- **THEN** that directory is scheduled for cleanup and removed

#### Scenario: Watcher state preserved
- **GIVEN** working-root retention and a watcher state directory outside
  `working_root_base`
- **WHEN** retention runs
- **THEN** no file in the watcher state directory is modified or deleted

### Requirement: Rolling archive retention overrides
A structured rolling-archive retention policy MAY declare an ordered list of
`overrides`, each with a filename `glob` and optional `period`. The first
matching override applies to an entry; unmatched entries use the top-level
`period`. Omitted override fields fall back to the top-level value. Invalid
glob patterns or invalid override periods MUST fail configuration validation.

#### Scenario: Glob override applies period deviation
- **GIVEN** an archive with top-level `period: 14d` and an override glob
  `*SRFMAP_AX*` with `period: 400d`, and a 30-day-old matching file plus an
  unmatched 30-day-old file
- **WHEN** rolling retention runs
- **THEN** the matching file is kept by the override period and the unmatched
  file is scheduled for removal

#### Scenario: Unmatched entries use top-level policy
- **GIVEN** a top-level policy with `period: 14d` and `keep_last: 0` and an
  expired entry matching no override glob
- **WHEN** rolling retention runs
- **THEN** the unmatched entry is scheduled for removal

#### Scenario: Invalid override rejected
- **GIVEN** an archive retention override with a malformed glob or an invalid
  `period`
- **WHEN** configuration validation runs
- **THEN** validation fails with a diagnostic identifying the invalid override
  field

### Requirement: Rolling archive keep_last floor
A structured rolling-archive retention policy MAY declare `keep_last`, a
non-negative integer at archive level or per override, where `0` disables the
floor and `N` retains the newest `N` matched entries by modification time even
when expired. Negative values MUST fail validation. Dry-run and sweep reports
MUST list entries retained only because of `keep_last`, with a reason.

#### Scenario: Glob override keep_last keeps newest matched
- **GIVEN** an override glob `*WATREF_AX*` with `keep_last: 1` and two expired
  matching files with different modification times
- **WHEN** rolling retention runs
- **THEN** the newest matching file is kept and the older matching file is
  scheduled for removal

#### Scenario: keep_last zero disables floor
- **GIVEN** an override with `keep_last: 0` and expired matching entries
- **WHEN** rolling retention runs
- **THEN** all expired matching entries are scheduled for removal

#### Scenario: Negative keep_last rejected
- **GIVEN** an archive retention policy or override with a negative `keep_last`
- **WHEN** configuration validation runs
- **THEN** validation fails with a diagnostic naming `keep_last`

#### Scenario: Kept entries reported
- **GIVEN** an expired entry retained by a `keep_last` floor
- **WHEN** a dry-run or real sweep runs
- **THEN** the report lists the entry as kept with a `keep_last` reason and no
  cleanup intent is created for it

### Requirement: Rolling archive retention execution
Rolling retention MUST inspect only top-level entries directly under each
opted-in archive root and remove entries older than the archive period using
modification time. It MUST NOT delete the archive root, follow paths escaping
the archive root, or delete artifact or publication metadata records. Entries
younger than the cutoff MUST be kept; missing or unreadable archives MUST report
errors without aborting other archives.

#### Scenario: Old top-level entry removed
- **GIVEN** an opted-in archive containing an old top-level file and directory
- **WHEN** rolling retention runs
- **THEN** both old top-level entries are scheduled for removal

#### Scenario: Young entry kept and nested old file not independently removed
- **GIVEN** an opted-in archive with a young top-level directory containing an
  old file
- **WHEN** rolling retention runs
- **THEN** the young top-level directory and its contents are kept

#### Scenario: Artifact metadata preserved
- **GIVEN** an old published archive entry with artifact and publication rows in
  the store
- **WHEN** rolling archive retention removes the entry
- **THEN** the artifact and publication metadata rows remain unchanged

#### Scenario: Missing archive error is isolated
- **GIVEN** two opted-in archives where one root path does not exist
- **WHEN** rolling retention runs
- **THEN** the missing-root error is reported and the existing archive is still
  evaluated

### Requirement: Durable cleanup worker boundary
Retention filesystem deletion MUST use durable cleanup intents and attempts
processed by a worker; retention policy code MUST NOT directly remove
directories. Intents MUST commit atomically with the associated control-plane
purge where applicable and MUST support claim tokens, retries, missing-target
success, and recovery after restart. The worker MUST reject paths outside
allowed roots and persist failed results for retry and audit.

#### Scenario: Purge and cleanup intent commit together
- **GIVEN** an expired terminal working-root task selected for deletion
- **WHEN** the control-plane purge transaction commits
- **THEN** the task/run rows are deleted and a durable cleanup intent for its
  working root exists in the same commit

#### Scenario: Worker removes intent target and records result
- **GIVEN** a pending cleanup intent for an allowed working-root path
- **WHEN** the cleanup worker processes the assignment
- **THEN** it removes the target and records a successful result for the intent

#### Scenario: Missing target retry succeeds idempotently
- **GIVEN** a cleanup intent whose target directory is already absent after a
  previous attempt or external removal
- **WHEN** the worker retries the intent
- **THEN** the attempt records success without error

#### Scenario: Restart recovers stale claim
- **GIVEN** a cleanup intent claimed by a worker that stopped before reporting a
  result
- **WHEN** the daemon restarts and recovery runs
- **THEN** the stale attempt is recovered and the intent becomes claimable again

#### Scenario: Escaping path rejected
- **GIVEN** a cleanup assignment whose path resolves outside its allowed archive
  or working-root base
- **WHEN** the worker executes the assignment
- **THEN** the assignment fails without deleting any path and the failure is
  recorded

### Requirement: Retention infrastructure preflight
Before any non-dry-run sweep mutation, the daemon MUST verify that configured
retention audit-log infrastructure is writable (`storage.log_dir` and
`retention.log`). Preflight failure MUST abort with an infrastructure error before
DB, filesystem, cleanup-intent, or audit-log changes. Dry-run MUST skip writable
preflight and stay side-effect free. Post-preflight log append failures MUST remain
non-reversing and reported.

#### Scenario: Preflight failure aborts before cleanup
- **GIVEN** expired working-root tasks or archive entries and a configured
  `storage.log_dir` whose `retention.log` cannot be created or opened for append
- **WHEN** a non-dry-run sweep runs
- **THEN** the sweep aborts with an infrastructure-preflight error and no tasks,
  runs, roots, archive entries, cleanup intents, or log lines are changed

#### Scenario: Dry-run skips writable log preflight
- **GIVEN** expired retention candidates and a configured `storage.log_dir` that is
  not writable
- **WHEN** a dry-run sweep runs
- **THEN** it returns the projected report without touching log infrastructure or
  mutating DB/filesystem state

#### Scenario: Post-preflight log failure does not reverse cleanup
- **GIVEN** preflight succeeds and a cleanup deletion succeeds but `retention.log`
  cannot be appended afterwards
- **WHEN** retention completes
- **THEN** the cleanup result remains recorded in durable cleanup state and the log
  failure is reported without restoring deleted data

### Requirement: On-demand retention sweep
The daemon MUST expose an operator-authorized maintenance operation that
executes one immediate retention sweep with configured policies and optional
filters. A dry run MUST evaluate selection and return projected work without DB
or filesystem mutation, cleanup-intent creation, or `retention.log` writes. A
station filter MUST restrict work to that station's working-root tasks and MUST
skip rolling-archive and orphan-root scopes.

#### Scenario: On-demand sweep executes configured policies
- **GIVEN** retention policies configured with working-root and archive scopes
- **WHEN** an authorized on-demand sweep request runs without a station filter
- **THEN** the daemon evaluates both scopes and returns the resulting report

#### Scenario: Dry-run reports planned cleanup without mutation
- **GIVEN** expired tasks and rolling-archive entries with `dry_run=true`
- **WHEN** the on-demand sweep runs
- **THEN** the report describes projected deletions, and no DB rows, files,
  cleanup intents, or retention log lines are changed

#### Scenario: Station filter restricts sweep to station
- **GIVEN** expired tasks for two stations and an archive with old entries
- **WHEN** an on-demand sweep runs with `station_id` set to one station
- **THEN** only that station's working-root tasks are evaluated and archive and
  orphan scopes are skipped

#### Scenario: Unknown station filter is a no-op
- **GIVEN** an on-demand sweep with `station_id` naming no known station
- **WHEN** the request runs
- **THEN** it succeeds with an empty report and removes nothing

#### Scenario: On-demand sweep works with scheduler deactivated
- **GIVEN** retention policies configured with `scheduler_enabled: false`
- **WHEN** an on-demand sweep runs
- **THEN** configured policies are evaluated even though the automatic schedule
  loop is inactive

### Requirement: Retention audit logging
The daemon MUST emit structured retention summaries and errors to stdout and,
when `storage.log_dir` is configured, MUST append item and sweep outcomes to
`retention.log`. Working-root lines MUST include `station_id` and task/run
identifiers; archive lines MUST include `archive_id` and relative path. The log
directory MUST NOT be inside `working_root_base` or an opted-in archive root.
Without `log_dir`, retention MUST log to stdout only and MUST NOT create files.

#### Scenario: retention.log records station and archive deletions
- **GIVEN** `storage.log_dir` configured and a sweep deleting a station working
  root and an archive entry
- **WHEN** retention completes
- **THEN** `retention.log` contains a working-root line with `station_id` and
  task/run identifiers and an archive line with `archive_id` and relative path

#### Scenario: No log directory uses stdout only
- **GIVEN** retention enabled without `storage.log_dir`
- **WHEN** retention completes
- **THEN** summaries are written to daemon stdout and no retention log file is
  created

#### Scenario: Log directory inside retention target rejected
- **GIVEN** `storage.log_dir` configured inside `working_root_base` or an
  opted-in archive root
- **WHEN** configuration validation runs
- **THEN** validation fails with a diagnostic naming the unsafe log directory

#### Scenario: Log write failure does not reverse cleanup
- **GIVEN** preflight succeeded and a cleanup deletion succeeds but
  `retention.log` cannot be appended afterwards
- **WHEN** retention completes
- **THEN** the cleanup result remains recorded in durable cleanup state and the
  log failure is reported without restoring deleted data
