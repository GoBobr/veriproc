import { useEffect, useState } from "preact/hooks";
import { useAuth } from "../state/auth";
import type { CleanReport } from "../api/types";

// DeleteTarget identifies what a DeleteDialog will delete: a whole task
// (retryIndex undefined) or one run of a task.
export interface DeleteTarget {
  taskID: string;
  retryIndex?: number;
  runID?: string;
}

interface Props {
  instanceID: string;
  targets: DeleteTarget[];
  onClose: () => void;
  // onDone fires once after every target was deleted successfully.
  onDone: () => void;
}

// mergeReports combines per-target cleaner reports into one aggregate. Counts
// are summed and ID/path slices concatenated; dry_run follows the first
// report (they are homogeneous within a dialog pass).
export function mergeReports(reports: CleanReport[]): CleanReport {
  const merged: CleanReport = {
    dry_run: reports[0]?.dry_run,
    counts: {},
    task_ids: [],
    run_ids: [],
    working_roots: [],
    working_roots_removed: 0,
    filesystem_errors: [],
  };
  for (const rep of reports) {
    for (const [k, v] of Object.entries(rep.counts ?? {})) {
      merged.counts![k] = (merged.counts![k] ?? 0) + v;
    }
    merged.task_ids!.push(...(rep.task_ids ?? []));
    merged.run_ids!.push(...(rep.run_ids ?? []));
    merged.working_roots!.push(...(rep.working_roots ?? []));
    merged.working_roots_removed = (merged.working_roots_removed ?? 0) + (rep.working_roots_removed ?? 0);
    merged.filesystem_errors!.push(...(rep.filesystem_errors ?? []));
  }
  return merged;
}

// COUNT_ORDER fixes the display order of the per-table deletion counts
// (mirrors the CLI).
const COUNT_ORDER = [
  "tasks", "runs", "jobs", "artifacts", "publications",
  "manifests", "manifest_entries", "deduplication_records",
  "canonicality_audits", "split_group_members", "task_history_entries",
  "provenance_links", "idempotency_records",
];

// reportText renders the full cleaner report as plain text, mirroring the
// CLI delete listing: counts, task/run IDs and working roots — one per line.
function reportText(rep: CleanReport): string {
  const lines: string[] = [];
  const counts = rep.counts ?? {};
  const countKeys = [
    ...COUNT_ORDER.filter((k) => counts[k] !== undefined && counts[k] !== 0),
    ...Object.keys(counts).filter(
      (k) => !COUNT_ORDER.includes(k) && counts[k] !== 0,
    ),
  ];
  if (countKeys.length > 0) {
    for (const k of countKeys) lines.push(`${k}: ${counts[k]}`);
    lines.push("");
  }
  if (rep.task_ids?.length) {
    lines.push("task ids:", ...rep.task_ids, "");
  }
  if (rep.run_ids?.length) {
    lines.push("run ids:", ...rep.run_ids, "");
  }
  if (rep.working_roots?.length) {
    lines.push("working roots to remove:", ...rep.working_roots, "");
  }
  if (rep.filesystem_errors?.length) {
    lines.push("filesystem errors:", ...rep.filesystem_errors, "");
  }
  return lines.join("\n");
}

// targetLabel renders the identifying reference of a delete target.
function targetLabel(t: DeleteTarget): string {
  return t.retryIndex === undefined ? t.taskID : `${t.taskID}/r${t.retryIndex}`;
}

export function DeleteDialog({ instanceID, targets, onClose, onDone }: Props) {
  const { client } = useAuth();
  const [preview, setPreview] = useState<CleanReport | null>(null);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [failures, setFailures] = useState<string[]>([]);

  const label =
    targets.length === 1
      ? targets[0].retryIndex === undefined
        ? `task ${targets[0].taskID}`
        : `run ${targets[0].taskID}/r${targets[0].retryIndex}`
      : `${targets.length} runs`;

  useEffect(() => {
    Promise.all(
      targets.map((t) =>
        t.retryIndex === undefined
          ? client.deleteTask(instanceID, t.taskID, true)
          : client.deleteRun(instanceID, t.taskID, t.retryIndex, true)
      )
    )
      .then((reports) => setPreview(mergeReports(reports)))
      .catch((e: unknown) =>
        setPreviewError(e instanceof Error ? e.message : String(e))
      );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const confirm = () => {
    setBusy(true);
    setFailures([]);
    (async () => {
      // Sequential: the gateway cancels non-terminal targets first and
      // waits for them to settle, so later deletes can be slow. A failed
      // target is recorded and the sweep continues with the remaining ones.
      let failed = false;
      for (const t of targets) {
        try {
          if (t.retryIndex === undefined) {
            await client.deleteTask(instanceID, t.taskID, false);
          } else {
            await client.deleteRun(instanceID, t.taskID, t.retryIndex, false);
          }
        } catch (e) {
          failed = true;
          setFailures((f) => [
            ...f,
            `${targetLabel(t)}: ${e instanceof Error ? e.message : String(e)}`,
          ]);
        }
      }
      if (!failed) {
        onDone();
        onClose();
      }
      setBusy(false);
    })();
  };

  return (
    <div class="dialog-backdrop" onClick={busy ? undefined : onClose}>
      <div class="dialog delete-dialog" onClick={(e) => e.stopPropagation()}>
        <div class="info-dialog-header">
          <h3>Delete {label}?</h3>
          <button class="icon-btn" onClick={busy ? undefined : onClose} title="Close" disabled={busy}>✕</button>
        </div>

        {previewError && <div class="err">Preview failed: {previewError}</div>}
        {failures.length > 0 && (
          <div class="err">Deletion failed for some targets (others were deleted):
            <ul class="delete-failures">
              {failures.map((f) => <li key={f}>{f}</li>)}
            </ul>
          </div>
        )}
        {!preview && !previewError && <div class="info-loading">Loading preview…</div>}

        {preview && (
          <>
            <p>
              This will irreversibly delete the following. Non-terminal runs are
              cancelled first (this can take up to two minutes per run).
            </p>
            <pre class="station-config-yaml delete-report" data-testid="delete-report" tabIndex={-1}>
              {reportText(preview)}
            </pre>
          </>
        )}

        <div class="actions">
          <button class="secondary" onClick={busy ? undefined : onClose} disabled={busy}>
            Cancel
          </button>
          <button class="danger" onClick={confirm} disabled={busy || !preview || !!previewError}>
            {busy ? "Deleting…" : "Delete"}
          </button>
        </div>
      </div>
    </div>
  );
}
