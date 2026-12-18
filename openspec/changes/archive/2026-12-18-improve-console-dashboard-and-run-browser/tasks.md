# Tasks

## 1. Dashboard ordering and controls

- [x] 1.1 Update the gateway's default `status_grouped` ordering to sort task IDs descending within each status group while preserving group precedence and other configured modes; verify with focused Go tests for `Station Row Rendering` (deterministic/default order, task-only occupants, and overflow).
- [x] 1.2 Left-align dashboard instance cards with 10px grid spacing and remove the separate force context-menu action while retaining the dialog checkbox; verify `Instance Card Alignment` and `Downstream Push Menu` with focused webapp tests and a wide/narrow viewport check.
- [x] 1.3 Update `docs/docs/10-web-console.md` for the default grouped order, card alignment, and single downstream push action; verify the documented `status_grouped` semantics match the implementation.

## 2. Run file metadata and symlinks

- [x] 2.1 Add literal symlink-target and escape metadata to tree entries without following escaping links; render it in the browser and verify `Working-Root Tree Browser` with Go filesystem tests and a webapp test that an escaping target is displayed but not opened.
- [x] 2.2 Return best-available date metadata for binary files and display size plus the correctly labeled creation-time-or-modification-time fallback; verify `Binary File Metadata` with filesystem metadata and frontend rendering tests.
- [x] 2.3 Update `docs/docs/10-web-console.md` to explain symlink target/escape display and the binary file date fallback; verify it describes the preserved working-root containment behavior.

## 3. Directional preview expansion

- [x] 3.1 Add optional byte-offset windows to the file-preview endpoint while retaining the configured per-request byte limit; verify head, tail, offset, and boundary behavior with focused filesystem and handler tests for `Directional Preview Expansion`.
- [x] 3.2 Add head-mode append and tail-mode prepend controls to the quick-view pane and hide them at the corresponding file boundary; verify both directions and bounded requests with webapp tests.
- [x] 3.3 Update `docs/docs/10-web-console.md` to document directional load-more behavior and bounded preview windows; verify the described controls and mode semantics match the API.

## 4. Paginated whole-file log search

- [x] 4.1 Add a read-only, working-root-contained gateway search endpoint for case-insensitive literal matching across a complete text/log file, with byte-cursor pagination, a 100-line and configured-byte response bound, visibly truncated oversized lines, and request-cancellation checks; verify `Whole-File Log Search` scenarios with Go helper and handler tests, including escaped paths and continuation behavior.
- [x] 4.2 Add debounced dynamic search, stale-query suppression, matching-line-only rendering, highlighting, and next-page controls in the task browser; verify query replacement, match highlighting, pagination, and empty results with webapp tests.
- [x] 4.3 Update `docs/docs/10-web-console.md` with whole-file search scope, matching behavior, pagination, and containment; verify the endpoint and user-visible behavior described match the implementation.

## 5. Integration verification

- [x] 5.1 Run `go test ./internal/console/...`, `npm test` and `npm run build` in `webapp`, and `openspec validate improve-console-dashboard-and-run-browser`; resolve any regressions before considering the change ready to archive.
