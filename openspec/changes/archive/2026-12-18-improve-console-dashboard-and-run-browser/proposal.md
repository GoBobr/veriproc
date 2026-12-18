# Proposal

## Why

The console’s dashboard ordering, downstream push menu, instance-card alignment, and run file browser can be clearer and more useful during routine operations. Operators need predictable descending task order, less duplicated force UI, visible symlink and binary-file metadata, and a way to search complete logs and expand the current preview without leaving the task page.

## What Changes

- Keep the dashboard’s default `status_grouped` status precedence, but order task IDs descending within each status group.
- Align instance cards to the left of their grid tracks and use a 10px outer gutter and gap.
- Keep one “Push to <station>” context-menu action per downstream station; retain the force checkbox only in the dialog.
- Show symlink targets and identify links that escape the working root without following them.
- Show binary file size and a best-available date, preferring creation time and falling back to modification time.
- Add dynamic, whole-file log search that displays only matching lines with query highlighting and paginated results.
- Add bounded “load more” controls that extend the preview toward the bottom in head mode and toward the top in tail mode.
- Update the console documentation and focused backend/frontend tests.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `console`: change default status-group ordering, instance-card alignment, downstream push menu behavior, working-root symlink and binary metadata display, and paginated whole-file log search with directional preview expansion.

## Impact

- **Affected layer:** operator console frontend and Go gateway.
- **Console API:** additive file metadata and log-search behavior plus offset-based preview windows; no upstream `veriprocd` REST, CLI, or executor changes.
- **Code areas:** `internal/console` filesystem and gateway handlers; `webapp/src` dashboard, task browser, downstream dialog, API client/types, and styles.
- **Verification:** Go filesystem/handler tests and focused webapp tests; update `docs/docs/10-web-console.md`.
- **Constraints:** preserve working-root containment; escaping symlinks remain non-navigable. Whole-file search results are paginated. Creation time is best effort, with modification time as fallback.
