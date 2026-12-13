# Design

## Context

The console already turns each upstream station summary into a station row in `internal/console/dashboard.go`. It deduplicates to the latest run per task, removes hidden and aged-out completed occupants, sorts the survivors, truncates to the visible slot count, and pads with empty slots. The browser renders this order as delivered.

Upstream slot occupants currently expose `kind`, task/run identity, `state`, and `terminal_at`, but not task creation time. Accepted tasks without runs already have timestamps in the task store. Run records are queried separately and need a joined or projected task timestamp for the station summary.

See `proposal.md` for motivation and the two delta specs for the required behavior.

## Goals / Non-Goals

**Goals:**

- Provide one console-wide `ui.task_order` setting with three clear policies.
- Preserve current behavior by default as `status_grouped`.
- Support status-independent task-ID ordering and newest-first task-creation ordering.
- Use the owning task's creation timestamp consistently for run-backed and task-only occupants.
- Reuse the existing visibility, deduplication, truncation, overflow, and rendering pipeline.

**Non-Goals:**

- Per-instance or per-station ordering configuration.
- Browser-side sorting or an interactive ordering control.
- Changes to execution state, persistence schema, task creation semantics, or slot appearance.
- Changes to which tasks are visible.
- Rewriting the order of all upstream summary slots independent of the console's task deduplication.

## Decisions

1. **Name the setting `ui.task_order` and name the modes after their actual ordering keys.**
   `task_id` sorts task IDs ascending; `created_at` sorts task creation time descending with task ID ascending as the tie-breaker; `status_grouped` preserves the current behavior. `status_grouped` is the default so existing configuration remains compatible.

   Alternatives considered: `slot_ordering` was less precise because the ordering rule is about tasks, not visual slot mechanics. `static`/`dynamic` were too ambiguous and did not leave a clear natural name for chronological ordering.

2. **Expose task creation time additively as `task_created_at`.**
   The station summary will include an optional-on-the-wire timestamp on every new-generated slot occupant, but it will be populated for every run-backed and task-only occupant. "Optional on the wire" only preserves compatibility with older daemons; the current daemon contract requires the field.

   A run list is already queried per summary. Its read projection will include `tasks.created_at` through a join (or equivalent store-side projection) rather than issuing one query per task. The task-only accepted-task query already returns `TaskRecord.CreatedAt`. `stations.Slot` will carry a UTC timestamp pointer alongside `terminal_at`.

   The timestamp is deliberately taken from `tasks`, not `runs`: one task may have multiple run rows, and sorting on a retry's creation time would move the task when an operator retries it.

3. **Extend the console wire model without changing its task identity semantics.**
   `console.SummarySlot` gains `TaskCreatedAt *time.Time` decoded from `task_created_at`. Existing custom JSON handling continues to distinguish task-only occupants from run-backed occupants by `run_id`/`retry_index` presence. No browser change is needed because the gateway returns slots in final display order.

4. **Apply one post-filter ordering decision in `ExpandStationRow`.**
   Add a typed task-order parameter (string or constants) passed from `g.cfg.UI.TaskOrder`. Preserve the current pools for `status_grouped`. For `task_id` and `created_at`, flatten the same already-filtered non-empty occupants and sort once before truncation; append empty slots afterward.

   - `task_id`: string comparison ascending.
   - `created_at`: compare non-nil timestamps; newer first. Equal timestamps compare task ID ascending. Missing timestamps sort after all timestamped occupants and then by task ID ascending. A missing timestamp is never replaced by run `created_at`, `terminal_at`, window times, or upstream position.
   - All modes use stable sorting and the existing empty-slot behavior.

   This keeps visibility and overflow policy identical across modes and ensures the selected order is applied before the visible-slot cap.

5. **Validate configuration strictly and default before validation.**
   `UIConfig.TaskOrder` defaults to `status_grouped`; accepted values are `task_id`, `created_at`, and `status_grouped`. An unknown value fails console startup with an error listing these accepted values. The setting is console-wide because it is a presentation choice for the whole console and avoids repeating it in each upstream instance entry.

## Risks / Trade-offs

- `task_id` and `created_at` ordering can place completed history before actionable failures. → This is intentional for static or chronological views; `status_grouped` remains the operational default and preserves actionable-first behavior.
- When reading an older upstream that omits `task_created_at`, chronological mode has no correct timestamp to use. → Missing timestamps sort last with a deterministic task-ID tie-breaker; the UI must not silently substitute a different timestamp.
- The current upstream summary fetches a bounded set of occupants before console deduplication and ordering. → This change conditions the order of the fetched visible occupants; it does not claim to provide a globally complete sorted task history. Existing caps and overflow behavior remain unchanged.
- Adding a join/projection to run reads can affect other callers if done broadly. → Prefer a summary-specific store query/projection or a narrow run-list projection, and keep `RunRecord` persistence semantics unchanged.

## Migration Plan

1. Deploy the updated daemon and console with the setting omitted; `status_grouped` preserves current behavior and the extra response field is additive.
2. Select `ui.task_order: task_id` for the e2e-vp console when desired and recreate the console only.
3. Roll back by restoring `status_grouped` (or removing the setting) and recreating the console. No data migration is involved.

## Open Questions

None.