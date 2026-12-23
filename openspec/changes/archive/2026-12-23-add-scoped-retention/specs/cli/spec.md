# Spec Delta

## ADDED Requirements

### Requirement: Retention Run Command
The CLI MUST provide `retention run [--dry-run] [--station STATION_ID]
[--force]` as a thin client over `POST /api/v1/maintenance/retention`.
`--dry-run` MUST map to `dry_run=true` and print projected work without issuing
a destructive call. `--station` MUST map to `station_id`. Without `--dry-run`,
the command MUST preview and prompt for confirmation unless `--force` skips the
confirmation. Output modes, stderr separation, and exit codes MUST follow the
existing CLI requirements.

#### Scenario: Dry-run retention command reports projected work
- **GIVEN** `retention run --dry-run`
- **WHEN** the command runs against the daemon
- **THEN** it calls the retention endpoint with `dry_run=true`, prints the
  projected report, and exits successfully

#### Scenario: Station filter passed to API
- **GIVEN** `retention run --dry-run --station watch`
- **WHEN** the command runs
- **THEN** the request body includes `station_id: "watch"`

#### Scenario: Confirmation prompt and force
- **GIVEN** `retention run` without `--dry-run` and with pending retention work
- **WHEN** the command runs without `--force`
- **THEN** it first requests a dry-run preview and prompts for confirmation
  before the destructive request; with `--force` it skips the prompt

#### Scenario: Retention command surfaces preflight error
- **GIVEN** the API returns a service-unavailable retention preflight failure
- **WHEN** `retention run` receives the response
- **THEN** the CLI writes the error to stderr and exits with the existing
  unavailable exit code without performing destructive cleanup

#### Scenario: Retention command surfaces API validation error
- **GIVEN** the API rejects a retention request with a validation error
- **WHEN** `retention run` receives the response
- **THEN** the CLI writes the error to stderr and exits with the documented
  validation/server-rejection exit code
