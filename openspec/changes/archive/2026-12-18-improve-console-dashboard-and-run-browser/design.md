# Design

## Context

See `proposal.md` for motivation and `specs/console/spec.md` for the behavior contract. The gateway already resolves each run's working root, checks file paths with `resolveInsideRoot`, serves bounded head/tail previews, and exposes read-only tree and file endpoints behind console authentication. The frontend currently previews one window at a time; the dashboard ordering is prepared by the gateway.

## Goals / Non-Goals

**Goals:**

- Implement the agreed dashboard and task-browser behaviors without changing upstream daemon APIs or adding persistent state.
- Keep each preview and search response bounded, with pagination for matching lines.
- Preserve authorization and filesystem containment for every new or extended read.

**Non-Goals:**

- Add a user-configurable dashboard sort control or change the `task_id`/`created_at` ordering modes.
- Follow escaping symlinks, add file download behavior, or change task submission semantics.
- Search binary files, support regular-expression or multi-line queries, or index logs persistently.

## Decisions

### Dashboard and push UI

- Keep `status_grouped` as the default and preserve its running, queued, failed/cancelled, completed precedence. Reverse only task-ID ordering inside each group; leave the other configured ordering modes unchanged.
- Align grid items to the start of their tracks and use 10px grid padding and gaps. Keep the existing maximum card width so left alignment does not make cards stretch across wide tracks.
- Keep a single downstream push menu item for each target. The dialog remains the sole place to select force, with force initially unchecked.

### Symlink and binary metadata

- Add the symlink's literal target and an escape indicator to tree-entry metadata. Determine escape status using the existing working-root resolution check; render the target in the browser, but do not follow an escaping link. Continue rejecting attempts to navigate to or preview that target.
- Extend file-preview metadata with the best available timestamp. Prefer filesystem creation/birth time where the platform exposes it; otherwise use modification time, and label which timestamp is shown. Keep size in bytes. Use platform-specific metadata only behind portable code so unsupported platforms retain the fallback.

### Bounded preview windows

- Extend the existing file endpoint with an optional non-negative byte offset. Keep the current mode-based initial head/tail behavior and the configured maximum request size.
- In head mode, the next request begins at the end of the currently displayed window and its content is appended. In tail mode, request the preceding byte window and prepend it. Use the response offset and byte count as the window boundaries, accounting for partial UTF-8 characters as the existing preview does.
- Show the load-more control only when bytes remain in that direction. This keeps preview behavior independent from whole-file search.

### Whole-file search

- Add a read-only gateway search endpoint for a selected text/log file. Require a path and non-empty query; accept a continuation cursor for later result pages. Return matching lines and an optional next cursor. Treat the query as a case-insensitive literal substring, not a regular expression.
- Search from the start of the file for a new query and continue from the returned byte cursor for later pages. Bound each response to at most 100 matching lines and the configured preview byte limit, whichever is reached first. If one matching line exceeds the remaining byte budget, return a visibly truncated line and advance the cursor past the complete source line.
- Reuse working-root resolution and reject paths that escape through symlinks. Keep the endpoint read-only under existing console authentication and do not persist query or index data.
- Debounce frontend input, reset the cursor/results when the query changes, and ignore stale responses. Render only the current page's matching lines and highlight literal query occurrences. Offer a next-results control when a continuation cursor exists.

## Risks / Trade-offs

- **Creation time is unavailable on some filesystems or platforms** → Prefer a supported birth-time value and explicitly fall back to modification time; never imply that the fallback is creation time.
- **Repeated full-file scans can increase disk I/O for rapidly changing queries** → Debounce input, cancel obsolete requests where possible, check request cancellation during scanning, and cap each response.
- **Logs may change between result pages** → Include file metadata with search responses and restart pagination if the file changes while results are being browsed.
- **Byte windows can begin or end inside a line** → Keep preview offsets explicit and preserve bounded reads; whole-file search independently returns complete matching lines, subject to the response line-size bound.
- **A symlink may change after its target is inspected** → Keep the existing containment check on every navigation, preview, image, and search request; displayed target metadata is informational only.

## Migration Plan

No database migration, new configuration, upstream API change, or dependency is required. The console gateway and frontend can be deployed together; added response fields and the search route are additive. Rollback is the ordinary application rollback, which restores the former ascending grouped order and preview UI.
