# Tasks

## 1. Gateway search location and direction support

- [x] 1.1 Extend `SearchMatch` with `byte_offset` and add an optional search direction to `SearchFile`/its cursor handling while keeping forward search fields, limits, and behavior unchanged.
- [x] 1.2 Implement backward whole-file search scanning from a cursor/EOF in bounded chunks with line-boundary handling, returning matches in backward traversal order and preserving `SearchMaxLines`, preview byte budget, truncation, and continuation rules.
- [x] 1.3 Extend the run search handler to parse optional `direction=forward|backward`, pass it to `SearchFile`, and keep existing path containment, missing-file, and `file_changed` conflict mappings for both directions.
- [x] 1.4 Add Go tests for search match byte offsets, forward result order, backward result order and continuation, file-boundary matches, empty files, long lines across scan chunks, match/byte caps, working-root containment, escaping symlinks, and file-change conflicts. (Covers: Search defaults to unfiltered log view, Search is constrained to the working root, Search result pages are bounded, Backwards reverses search direction, Match navigation stays inside the working root.)

## 2. Gateway bounded match-centered preview

- [x] 2.1 Add optional `around` byte offset support to preview options and response (including additive target offset relative to returned content), aligning reads to line boundaries and staying within configured preview byte limits; preserve head/tail/offset preview and binary/large-file skip behavior.
- [x] 2.2 Extend the run file handler/API route parsing to accept the additive `around` option and reject invalid/out-of-root values consistently with preview containment.
- [x] 2.3 Add Go tests for match-centered windows near BOF/middle/EOF, line-boundary alignment, precise `around_offset`, byte-limit bounding, long matching lines, and working-root/escaping-symlink containment. (Covers: Unfiltered search jumps to a match, Match navigation stays inside the working root.)

## 3. Frontend API and search client

- [x] 3.1 Update console API types and client methods for `SearchMatch.byte_offset`, search `direction`, backward continuation, and preview `around` with `around_offset`.
- [x] 3.2 Ensure the frontend search API helpers preserve cancellation/request isolation and surface existing conflict/error states for both directions.

## 4. Task-page unfiltered log search and navigation UI

- [x] 4.1 Add the `filter` checkbox to the right of the log search field, defaulting to unchecked and resetting when the selected file changes; keep the shared query and clear `×` button.
- [x] 4.2 In unfiltered mode, render the ordinary log preview, run whole-file search after the existing debounce, request a bounded window around the first match in the active direction, scroll that match into view, and highlight the current match and other visible occurrences safely as text.
- [x] 4.3 Preserve the existing filtered matching-lines view, highlighting, pagination, and `Load more matches` behavior when the checkbox is checked; switching the checkbox with an active query switches modes for that query.
- [x] 4.4 Add `<`, `>`, and `backwards` controls with disabled/grayed states when the query is empty or no matches exist, previous/next traversal with page fetches and wrap at true file boundaries, direction reversal restarting from the appropriate boundary, current match line number in the navigation bar (without a total match count), and clear resetting query/match/line-number/direction/navigation state.
- [x] 4.5 Guard asynchronous search/preview/navigation work against stale responses from prior queries, files, modes, or directions, and expose loading/empty states without blocking the preview.
- [x] 4.6 Add styling and accessible labels/disabled attributes for the filter checkbox, navigation controls, current/other highlights, and match status.
- [x] 4.7 Reuse the loaded match-centered preview window when navigating to matches within it, updating highlight/scroll/line number without another preview request; fetch a new window only for matches outside it.

## 5. Frontend tests

- [x] 5.1 Add webapp tests verifying the filter checkbox defaults to unchecked and sits after the search field, unfiltered search keeps surrounding log lines visible, requests a bounded window, scrolls to and highlights the match, shows the current match line number in the navigation bar, and replaces match state when the query changes. (Covers: Search defaults to unfiltered log view, Unfiltered search jumps to a match.)
- [x] 5.2 Add webapp tests verifying filtered mode shows only matching lines with highlighting and pagination, and toggling the checkbox switches views for an active query. (Covers: Search shows matching lines, Toggling filter switches view for the current query.)
- [x] 5.3 Add webapp tests verifying `<`, `>`, and `backwards` are disabled/grayed for empty queries and no-match results, enabled when matches exist, navigate previous/next with wrap, and `backwards` reverses direction and selects the boundary match. (Covers: Navigation controls are enabled only when matches exist, Previous and next wrap at file boundaries, Backwards reverses search direction.)
- [x] 5.4 Add webapp tests verifying clear (`×`) resets query, highlights, matches, current line number, direction, and disabled control states, and that stale responses do not overwrite newer query/direction/file selections. (Covers: Clearing search resets navigation.)
- [x] 5.5 Add webapp tests verifying navigation between matches within one loaded window reuses the existing preview/DOM, moves the current highlight/line number/scroll, and fetches a new window only when the target lies outside it. (Covers: Navigation reuses loaded match content, Navigation fetches a window only when leaving loaded content.)

## 6. Documentation and verification

- [x] 6.1 Update `docs/docs/10-web-console.md` to document the default unfiltered log search, optional `filter` checkbox, match highlighting/navigation controls, direction reversal and wrap behavior, disabled states, and clear reset.
- [x] 6.2 Run focused and relevant Go tests (`go test ./internal/console/...`), webapp tests/build (`npm test`, `npm run build`), and `openspec validate task-log-search-navigation`; fix any failures.
