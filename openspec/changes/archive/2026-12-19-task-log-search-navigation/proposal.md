# Proposal

## Why

The task-page log search currently always filters the view to matching lines, which hides surrounding log context. Operators also need normal find-in-file behavior: keep the full log visible, jump to a match, and move between matches without losing the rest of the log. Filtering remains useful, so it should stay available as an explicit option.

## What Changes

- Keep the existing whole-file, case-insensitive literal search and its filtered matching-line view, but make filtering optional with a **filter** checkbox to the right of the search field.
- Default the **filter** checkbox to unchecked. Checked keeps today's filtered lines-only view and existing result pagination; unchecked keeps the ordinary log preview visible.
- When unchecked, entering a query searches the complete file and scrolls to the first match in the active search direction, highlighting the current match while leaving surrounding log lines available.
- Add match-navigation controls: `<` (previous match), `>` (next match), and `backwards` toggling the search direction. The arrow controls wrap at file boundaries; `backwards` reverses the active traversal direction and the initial match selection (forward starts at the top of the file, backward starts at the end).
- When a match is current, show its line number in the navigation bar; do not precompute a total match count for now.
- Enable the navigation controls only when a non-empty query has at least one located match; otherwise disable/gray them out. The existing clear `×` button resets the query, match state, and navigation.
- Extend the console gateway's search result metadata additively with match location information and direction support so the browser can fetch bounded preview windows around the current match without reading the whole file into the browser. No upstream daemon REST, CLI, or executor behavior changes.
- Update the console documentation and focused Go/frontend tests.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `console`: whole-file log search becomes optionally filtered, and the unfiltered log view gains match highlighting, scrolling, previous/next navigation, direction reversal, and disabled control states.

## Impact

- **Affected layer:** operator console frontend and Go gateway.
- **Console API:** additive search response/request fields for match locations and search direction, plus bounded match-centered preview windows; no upstream `veriprocd` API, CLI, or executor changes.
- **Code areas:** `internal/console` filesystem search/preview handlers; `webapp/src/pages/TaskPage.tsx`, API client/types, and styles.
- **Verification:** Go search/preview tests and webapp tests for both filter states, match navigation, direction reversal, boundaries, disabled states, and working-root containment.
- **Documentation:** update `docs/docs/10-web-console.md`.
- **Assumptions for review:** the filter checkbox defaults to unchecked; the default direction is forward/top-to-bottom; navigation wraps at file ends; filtered mode keeps its existing presentation and pagination without the new navigation controls; total match counting is deferred and the navigation bar shows the current match line number instead.
