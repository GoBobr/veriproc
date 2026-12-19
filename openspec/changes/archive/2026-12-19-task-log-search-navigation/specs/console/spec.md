## MODIFIED Requirements

### Requirement: Whole-File Log Search

The console SHALL provide dynamic search across the complete contents of a selected text or log file, with an optional filter mode that limits the result view to matching lines.

#### Scenario: Search defaults to unfiltered log view

- **GIVEN** a text or log file is selected and the filter checkbox is unchecked
- **WHEN** the user enters a non-empty search query
- **THEN** the console MUST search the complete file using a case-insensitive literal substring match and keep the ordinary log preview visible
- **AND** it MUST scroll to the first match in the active search direction and highlight the current match
- **AND** changing the query MUST replace the prior match set with matches for the new query

#### Scenario: Search shows matching lines

- **GIVEN** a text or log file is selected and the user checks the filter checkbox while a non-empty query is present
- **WHEN** search results are displayed
- **THEN** the console MUST search the complete file using a case-insensitive literal substring match, show only matching lines, and highlight each query match
- **AND** results MUST be paginated when more matching lines exist than fit in one result page
- **AND** changing the query MUST replace the prior results with results for the new query

#### Scenario: Toggling filter switches view for the current query

- **GIVEN** a non-empty search query is active for a selected text or log file
- **WHEN** the user changes the filter checkbox state
- **THEN** the console MUST switch between the ordinary log view with match navigation and the filtered matching-lines view for the same query
- **AND** the filter checkbox MUST be positioned to the right of the search field and MUST default to unchecked

#### Scenario: Search is constrained to the working root

- **GIVEN** a search request targets a file path
- **WHEN** the gateway resolves the path
- **THEN** it MUST enforce the same working-root containment as file preview
- **AND** it MUST NOT search through a symlink that escapes the working root

#### Scenario: Search result pages are bounded

- **GIVEN** a search has more matching lines than fit in one response
- **WHEN** a result page is returned
- **THEN** it MUST contain no more than 100 matching lines and MUST respect the configured preview byte limit
- **AND** a matching line that exceeds the remaining byte budget MUST be visibly marked as truncated
- **AND** the continuation MUST advance past the complete source line

## ADDED Requirements

### Requirement: Log Search Navigation

The console SHALL let the user move between whole-file search matches while keeping the ordinary log preview visible in unfiltered mode.

#### Scenario: Unfiltered search jumps to a match

- **GIVEN** a text or log file is selected, the filter checkbox is unchecked, and a non-empty query matches content in the file
- **WHEN** the search completes
- **THEN** the pane MUST keep the ordinary log content visible, scroll to the first match in the active search direction, and highlight the match
- **AND** it MUST show the current match's line number in the navigation bar
- **AND** it MUST fetch a bounded preview window around that match rather than loading the complete file into the browser

#### Scenario: Navigation reuses loaded match content

- **GIVEN** an unfiltered search has a bounded preview window containing multiple matching lines
- **WHEN** the user activates `<` or `>` and the target match lies within the currently loaded preview window
- **THEN** the pane MUST move the highlight and scroll position to the target match without requesting another preview window or reloading the log content
- **AND** the navigation bar MUST show the target match's line number

#### Scenario: Navigation fetches a window only when leaving loaded content

- **GIVEN** an unfiltered search has a loaded bounded preview window
- **WHEN** the user activates `<` or `>` and the target match lies outside the currently loaded window
- **THEN** the pane MUST fetch a new bounded preview window around the target match
- **AND** it MUST continue to show the target match's line number and highlight

#### Scenario: Navigation controls are enabled only when matches exist

- **GIVEN** a text or log file is selected and the filter checkbox is unchecked
- **WHEN** the query is empty or no matches are located in the file
- **THEN** the previous (`<`), next (`>`), and `backwards` controls MUST be disabled and visibly grayed out
- **AND** when a non-empty query locates at least one match, those controls MUST be enabled

#### Scenario: Previous and next wrap at file boundaries

- **GIVEN** unfiltered search has located multiple matches in a file
- **WHEN** the user activates `<` or `>`
- **THEN** the pane MUST move to the previous or next match in the active search direction and highlight it
- **AND** navigation MUST wrap from the first to the last match and from the last to the first match when crossing a file boundary

#### Scenario: Backwards reverses search direction

- **GIVEN** unfiltered search has located matches in a file
- **WHEN** the user activates the `backwards` control
- **THEN** the active search direction MUST reverse
- **AND** the pane MUST select the first match encountered from the boundary for the new direction, starting at the bottom of the file for backward search and at the top for forward search
- **AND** subsequent `<` and `>` navigation MUST use the reversed direction

#### Scenario: Clearing search resets navigation

- **GIVEN** unfiltered search has an active query and located matches
- **WHEN** the user activates the clear (`×`) button
- **THEN** the query, match highlight, current line number, and located match state MUST be cleared
- **AND** the navigation controls MUST become disabled

#### Scenario: Match navigation stays inside the working root

- **GIVEN** unfiltered search navigates to a match far into a selected log file
- **WHEN** the gateway serves the bounded window around that match
- **THEN** it MUST enforce the same working-root and escaping-symlink containment as file preview
- **AND** it MUST not read the complete file into memory or return more than the configured preview byte limit
