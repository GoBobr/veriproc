import { useMemo, useState } from "preact/hooks";
import { useAuth } from "../state/auth";
import type {
  OnExistingPolicy,
  RepublishResponse,
  StationRun,
} from "../api/types";

interface Props {
  instanceID: string;
  stationID?: string;
  runs: StationRun[];
  onClose: () => void;
  onAccepted: () => void;
}

type RowState = "ready" | "ineligible" | "queueing" | "accepted" | "error";

type RowResult = {
  state: RowState;
  detail?: string;
};

function isRepublishable(run: StationRun): boolean {
  return run.state === "complete" || run.state === "failed" || run.state === "finalizing";
}

function runRef(run: StationRun): string {
  return run.run_ref || `${run.task_id}/r${run.retry_index}`;
}

// BulkPublicationDialog is the station-page group operation. It leaves the
// authorization and per-run eligibility decisions to the existing gateway and
// upstream republish endpoints; the browser only coalesces operator intent
// into one dialog and reports each run's independent outcome.
export function BulkPublicationDialog({
  instanceID,
  stationID,
  runs,
  onClose,
  onAccepted,
}: Props) {
  const { client } = useAuth();
  const [policy, setPolicy] = useState<OnExistingPolicy>("verify");
  const [skipAck, setSkipAck] = useState(false);
  const [force, setForce] = useState(false);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [results, setResults] = useState<Record<string, RowResult>>({});

  const eligible = useMemo(() => runs.filter(isRepublishable), [runs]);
  const hasEligible = eligible.length > 0;

  const setResult = (runID: string, result: RowResult) => {
    setResults((prev) => ({ ...prev, [runID]: result }));
  };

  const submit = async () => {
    setError(null);
    if (!hasEligible) {
      setError("None of the selected runs can be republished.");
      return;
    }
    if (policy === "skip" && !skipAck) {
      setError("Acknowledge that existing targets are preserved without byte verification.");
      return;
    }
    if (force && policy !== "overwrite") {
      setError("Force requires the overwrite policy.");
      return;
    }
    if (force && reason.trim() === "") {
      setError("Force requires a reason.");
      return;
    }

    setBusy(true);
    setSubmitted(true);
    const initial: Record<string, RowResult> = {};
    for (const run of runs) {
      initial[run.run_id] = isRepublishable(run)
        ? { state: "queueing" }
        : { state: "ineligible", detail: `state ${run.state} is not eligible` };
    }
    setResults(initial);

    let next = 0;
    let acceptedCount = 0;
    const worker = async () => {
      while (next < eligible.length) {
        const run = eligible[next++];
        try {
          const out: RepublishResponse = await client.republishRun(
            instanceID,
            run.task_id,
            run.retry_index,
            {
              on_existing: policy,
              force: force || undefined,
              reason: reason.trim() || undefined,
            }
          );
          acceptedCount++;
          const publications = out.publications?.length ?? 0;
          const runState = out.internal_state ?? out.state;
          setResult(run.run_id, {
            state: "accepted",
            detail: `${publications} publication${publications === 1 ? "" : "s"} queued${
              runState ? `; run ${runState}` : ""
            }`,
          });
        } catch (e: unknown) {
          setResult(run.run_id, {
            state: "error",
            detail: e instanceof Error ? e.message : String(e),
          });
        }
      }
    };
    await Promise.all(
      Array.from({ length: Math.min(4, eligible.length) }, () => worker())
    );
    setBusy(false);
    if (acceptedCount > 0) onAccepted();
  };

  const rows = runs.map((run) => {
    const result = results[run.run_id] ?? (
      isRepublishable(run)
        ? { state: "ready" as RowState }
        : {
            state: "ineligible" as RowState,
            detail: `state ${run.state} is not eligible`,
          }
    );
    return { run, result };
  });

  return (
    <div class="dialog-backdrop" onClick={busy ? undefined : onClose}>
      <div
        class="dialog publication-dialog"
        role="dialog"
        aria-label="Repeat publish selected runs"
        onClick={(e) => e.stopPropagation()}
      >
        <div class="info-dialog-header">
          <h3>Repeat publish — {instanceID} / {stationID ?? "selected runs"}</h3>
          <button
            class="icon-btn"
            onClick={busy ? undefined : onClose}
            title="Close"
            disabled={busy}
          >
            ✕
          </button>
        </div>

        {error && <div class="err">{error}</div>}
        <p class="publication-queued">
          Queue all validated publications for each eligible selected run.
          Runs without validated publications will report an error.
        </p>

        <div class="publication-list" aria-live="polite">
          {rows.map(({ run, result }) => (
            <div class="publication-row bulk-publication-row" key={run.run_id}>
              <span class="publication-name">{runRef(run)}</span>
              <span class="publication-target">{run.state}</span>
              <span class={`publication-state state-${result?.state ?? "ready"}`}>
                {result
                  ? `${result.state}${result.detail ? ` — ${result.detail}` : ""}`
                  : isRepublishable(run)
                    ? "ready"
                    : "ineligible"}
              </span>
            </div>
          ))}
        </div>

        {!submitted && (
          <>
            <label class="publication-field">
              Existing target policy
              <select
                aria-label="Existing target policy"
                value={policy}
                disabled={busy}
                onChange={(e) =>
                  setPolicy((e.target as HTMLSelectElement).value as OnExistingPolicy)
                }
              >
                <option value="verify">verify</option>
                <option value="overwrite">overwrite</option>
                <option value="skip">skip</option>
              </select>
            </label>

            {policy === "skip" && (
              <label class="publication-ack">
                <input
                  type="checkbox"
                  checked={skipAck}
                  disabled={busy}
                  onChange={(e) => setSkipAck((e.target as HTMLInputElement).checked)}
                />
                I understand that existing targets are preserved without byte verification
                (successful outcomes will be <code>skipped_existing</code>).
              </label>
            )}

            <label class="publication-ack">
              <input
                type="checkbox"
                checked={force}
                disabled={busy}
                onChange={(e) => setForce((e.target as HTMLInputElement).checked)}
              />
              Force overwrite even when targets are downstream inputs
            </label>
            {force && (
              <label class="publication-field">
                Reason
                <input
                  type="text"
                  value={reason}
                  disabled={busy}
                  onInput={(e) => setReason((e.target as HTMLInputElement).value)}
                />
              </label>
            )}
          </>
        )}

        <div class="actions">
          <button class="secondary" onClick={busy ? undefined : onClose} disabled={busy}>
            {submitted ? "Close" : "Cancel"}
          </button>
          {!submitted && (
            <button
              class="primary"
              onClick={() => void submit()}
              disabled={busy || !hasEligible}
            >
              {busy
                ? "Queueing…"
                : `Queue repeat publish (${eligible.length})`}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}