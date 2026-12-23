# Spec Delta

## ADDED Requirements

### Requirement: Maintenance retention endpoint
The API MUST provide `POST /api/v1/maintenance/retention` for an immediate sweep
using configured policies. It MUST accept optional `dry_run` and `station_id`,
reject unknown fields, return a structured report of counts, item identifiers,
skipped active work, and errors, require operator authorization when auth is
enabled, and return `dependency_unavailable` on non-dry-run preflight failure
without mutating data. Dry-run and station semantics follow retention.

#### Scenario: On-demand retention endpoint returns report
- **GIVEN** an authorized caller and configured retention policies
- **WHEN** the caller posts a valid body to `/api/v1/maintenance/retention`
- **THEN** the API executes the sweep and returns the structured retention
  report

#### Scenario: Retention endpoint rejects unknown fields
- **GIVEN** a retention request body containing an unsupported field
- **WHEN** the request is posted to `/api/v1/maintenance/retention`
- **THEN** the API returns an invalid-request error and performs no sweep

#### Scenario: Retention endpoint reports infrastructure preflight failure
- **GIVEN** a non-dry-run retention request and unavailable audit-log
  infrastructure
- **WHEN** the caller posts to `/api/v1/maintenance/retention`
- **THEN** the API returns a service-unavailable `dependency_unavailable` error
  and performs no destructive sweep

#### Scenario: Retention endpoint requires operator authorization
- **GIVEN** API authentication enabled and a reader or unauthenticated caller
- **WHEN** the caller invokes `/api/v1/maintenance/retention`
- **THEN** the request is rejected without running retention
