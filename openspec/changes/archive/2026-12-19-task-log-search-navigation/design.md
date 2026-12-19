# Design

## Context

The task-page log search currently streams the whole file through the console gateway search endpoint and renders only matching lines. The preview endpoint already supports bounded head, tail, and explicit byte-offset windows. Operators now need a normal find-in-file mode that keeps the log visible and moves between matches, while preserving the existing filtered view behind an optional checkbox.

The work affects only the operator console gateway (`internal/console`) and frontend (`webapp`). The upstream daemon API, CLI, and executor are unchanged.

## Goals / Non-Goals

**Goals:**

- Default to an unfiltered ordinary log view where search finds matches across the whole file and scrolls/highlights the current match.
- Provide `<`, `>`, and `backwards` controls with disabled states when no query/matches exist, wrapping at file boundaries, and reversed traversal direction.
- Keep the existing filtered matching-lines view and its pagination available when the `filter` checkbox is checked.
- Keep all file reads bounded, preserve working-root containment and escaping-symlink protection, and retain file-change detection.
- Extend the console search/preview contract additively so no upstream contract changes.

**Non-Goals:**

- Reading or transferring the complete log into the browser.
- Changing how logs are stored, produced, or exposed by the upstream daemon.
- Regular-expression search, case-sensitive mode, or persisted user preferences.
- Adding match navigation to the filtered matching-lines view.

## Decisions

### Frontend mode and control model

- Add a `filterMatches` boolean state defaulting to `false`, shown as a `filter` checkbox immediately to the right of the search field. It resets to `false` when the selected file changes, matching the existing search reset behavior.
- Keep one shared query state and clear `×` button. When the query is empty, no search runs and the ordinary preview remains in its current head/tail/expanded state.
- In unfiltered mode, keep the normal log preview rendered. Search results supply match locations; the pane requests a bounded window around the current match, scrolls that match into view, and applies two visual styles: current match and other occurrences in the window.
- Reuse the loaded match window when navigating between matches that are already inside its byte range (same file/query/run/reload context): update only the current highlight, scroll position, and navigation-bar line number without issuing another preview request. Fetch a new `around` window only when the target match falls outside the loaded content. This avoids disk reloads, lag, and flicker when several matches share the visible log window.
- Preserve the existing filtered mode code path (matching lines only, highlighted occurrences, `Load more matches`) behind the checkbox so existing behavior remains intact.
- Toggling the checkbox with a non-empty query switches mode and runs the corresponding search path for the same query. Toggling from filtered to unfiltered discards the filtered page list and starts unfiltered navigation from the active direction boundary.

### Match navigation semantics

- Default direction is forward (top to bottom). `<` moves to the previous match in traversal order and `>` to the next match in traversal order. In forward mode this means earlier/later in the file; in backward mode traversal order is reversed.
- When a match is current, display its line number in the navigation bar. Do not compute or display a total match count for now; the search response is bounded and exact totals would require a full-file scan. The line number is always available from the current match metadata.
- Crossing a loaded result page boundary fetches the next bounded search page in the active direction instead of collecting all matches in browser memory.
- If navigation moves past the true end of the file, it wraps to the boundary match by restarting a search from the opposite boundary (forward wrap requests a backward search from EOF; backward wrap requests a forward search from BOF) and selects the first match encountered. If no matches exist, the controls remain disabled and no navigation occurs.
- Pressing `backwards` flips the direction state and restarts the search from the boundary for that direction (EOF for backward, BOF for forward), selecting the first match from that boundary. The arrow controls remain tied to the active traversal order.
- Navigation and search requests use a request-generation guard/abort so stale responses from an older query, direction, or file selection cannot replace the current state. While a boundary fetch is in flight, controls reflect loading and avoid overlapping navigation.
- The clear button cancels pending requests and resets query, match list, current match line number, direction to forward, and disabled states, leaving the ordinary preview visible.

### Additive search API for location and direction

- Extend `SearchMatch` with `byte_offset` (byte offset of the start of the matching line) so the frontend can request a preview window around a match. Existing fields (`line_number`, `text`, `truncated`) remain unchanged.
- Extend the existing search endpoint query parameters with optional `direction=forward|backward` (default forward). Cursor tokens remain opaque and retain file size/modification metadata for the existing file-changed conflict behavior.
- Forward search keeps its bounded forward stream. Backward search scans the file backward in bounded chunks, handling lines spanning chunk boundaries, and returns matches in backward traversal order, still capped at `SearchMaxLines` (100) and the configured preview byte budget with the same oversized-line truncation/cursor-advance rules.
- Backward cursors encode the next scan position toward the file start. The response keeps `next_cursor`/`has_more` semantics relative to the requested direction, so the browser can page and detect true file boundaries without reading whole-file match lists.
- Working-root containment, escaping-symlink rejection, missing-file handling, and `file_changed` conflicts are applied identically for both directions.

### Bounded match-centered preview

- Extend `PreviewOptions`/`PreviewResponse` additively with an optional `around` byte offset (the current match's line byte offset). The gateway reads at most the configured preview byte limit, aligns the window to line boundaries so the target line is fully represented when it fits, and includes limited surrounding context.
- Return the window's starting offset through the existing `offset` field plus an additive `around_offset` giving the target match's byte offset relative to returned content, so the frontend can scroll precisely without guessing encodings or reading surrounding file bytes.
- Existing head/tail/explicit-offset preview and load-more behavior remain unchanged. The `filter` view continues using search-line results rather than `around` previews.

### Rendering and accessibility

- Highlight matches by splitting returned text into React text spans with ordinary `<mark>`-style elements; do not inject HTML, so log content cannot execute or break markup.
- Render the navigation buttons with explicit accessible labels/titles (`previous match`, `next match`, `backwards`) and native `disabled` state so grayed-out styling matches actual non-interactivity.
- Show a clear empty/no-match state distinct from a loading state, and keep the current match line number/status visible in the navigation bar without crowding the log.

## Risks / Trade-offs

- **Backward scanning complexity:** reading arbitrary lines backward requires chunk overlap and long-line handling. Keep the existing line/byte caps and add focused tests for matches across chunk boundaries, very long lines, empty files, and matches at BOF/EOF.
- **Wrap-around latency on large files:** finding the final/first match may require scanning from a boundary. Return bounded pages with a loading indicator and cancellation; do not block the UI or scan the entire file into memory.
- **Additive API compatibility:** new request parameters and response fields are optional/defaulted, so existing clients and tests continue to work.
- **State switching:** toggling filter or changing direction while a request is pending could race. Request generation guards and abort signals are required, covered by frontend tests.
- **Preview context around very long lines:** a matching line larger than the preview budget is shown truncated with the match window positioned as close as possible to the match byte offset; this is documented and tested rather than forcing unbounded reads.

## Migration Plan

No data migration or breaking API change is required. Deploy the updated console gateway and webapp together. Existing clients that omit `direction`/`around` receive forward search and existing preview behavior.

## Open Questions

None blocking. Recorded assumptions: `filter` defaults to unchecked each time the file/task view is opened; forward is the default direction; navigation wraps at file boundaries; filtered mode keeps existing pagination and does not show the new match navigation controls; total match counting is deferred and only the current match line number is shown.
