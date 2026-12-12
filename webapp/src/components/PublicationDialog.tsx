import { useMemo, useState } from "preact/hooks";
import { useAuth } from "../state/auth";
import { usePoll } from "../state/poll";
import type {
  OnExistingPolicy,
  Publication,
  RepublishResponse,
  RunArtifactsResponse,
} from "../api/types";

interface Props {
  instanceID: string;
  taskID: string;
  retryIndex: number;
  publications: Publication[];
  onClose: () => void;
  onAccepted: () => void;
}

// PublicationDialog enqueues repeat publication. It deliberately distinguishes
// the accepted/queued response from the terminal outcome observed by polling.
export function PublicationDialog({
  instanceID,
  taskID,
  retryIndex,
  publications,
  onClose,
  onAccepted,
}: Props) {
  const { client } = useAuth();
  const [selected, setSelected] = useState<string[]>(
    publications.map((p) => p.publication_id)
  );
  const [policy, setPolicy] = useState<OnExistingPolicy>("verify");
  const [skipAck, setSkipAck] = useState(false);
  const [force, setForce] = useState(false);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [accepted, setAccepted] = useState<RepublishResponse | null>(null);
  // Attempt counts observed before enqueue. A terminal publication row from
  // before this request must not make the dialog look complete.
  const [baselineAttempts, setBaselineAttempts] = useState<Record<string, number>>({});

  // Once accepted, poll the ordinary artifact representation until the
  // selected publications reach a terminal state. The dialog itself does not
  // perform or poll any privileged shortcut: the publication worker owns it.
  const liveQ = usePoll<RunArtifactsResponse>(
    () => client.listRunArtifacts(instanceID, taskID, retryIndex),
    accepted ? 2000 : 0,
    [instanceID, taskID, retryIndex, accepted !== null]
  );

  const livePublications = useMemo(() => {
    const out = new Map<string, Publication>();
    for (const artifact of liveQ.data?.items ?? []) {
      for (const pub of artifact.publication_summary?.publications ?? []) {
        out.set(pub.publication_id, pub);
      }
    }
    return out;
  }, [liveQ.data]);

  type ShownPublication = {
    publication_id: string;
    state: string;
    verification_outcome?: string;
  };
  const shown: ShownPublication[] = selected.map((id) => {
    const live = livePublications.get(id);
    const queued = accepted?.publications.find((p) => p.publication_id === id);
    const baseline = baselineAttempts[id] ?? queued?.attempt_count ?? 0;
    const advanced = !!live && (live.attempt_count ?? 0) > baseline;
    const inFlight = !!live && (live.publication_state === "pending" || live.publication_state === "publishing");
    // A terminal publication row from before this enqueue has the same
    // attempt count as the baseline; ignore it until the worker claims a new
    // attempt. A pending/publishing state is always current.
    const fresh = live && (!accepted || advanced || inFlight) ? live : undefined;
    if (fresh) {
      return {
        publication_id: id,
        state: fresh.publication_state,
        verification_outcome: fresh.verification_outcome,
      };
    }
    if (queued) {
      return {
        publication_id: id,
        state: queued.state,
        verification_outcome: undefined,
      };
    }
    const original = publications.find((p) => p.publication_id === id);
    return {
      publication_id: id,
      state: original?.publication_state ?? "pending",
      verification_outcome: original?.verification_outcome,
    };
  });
  const terminal = shown.filter(
    (p) => p.state === "published" || p.state === "failed"
  ).length;
  const finished = accepted !== null && shown.length > 0 && terminal === shown.length;

  const submit = () => {
    setError(null);
    if (selected.length === 0) {
      setError("Select at least one publication.");
      return;
    }
    if (policy === "skip" && !skipAck) {
      setError("Acknowledge that the existing target is preserved without byte verification.");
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
    const baseline: Record<string, number> = {};
    for (const id of selected) {
      baseline[id] = publications.find((p) => p.publication_id === id)?.attempt_count ?? 0;
    }
    setBaselineAttempts(baseline);
    client
      .republishRun(instanceID, taskID, retryIndex, {
        publication_ids: selected,
        on_existing: policy,
        force: force || undefined,
        reason: reason.trim() || undefined,
      })
      .then((out) => {
        setAccepted(out);
        onAccepted();
      })
      .catch((e: unknown) => {
        setError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => setBusy(false));
  };

  const toggle = (id: string) => {
    setSelected((prev) =>
      prev.includes(id) ? prev.filter((p) => p !== id) : [...prev, id]
    );
  };

  return (
    <div class="dialog-backdrop" onClick={busy ? undefined : onClose}>
      <div
        class="dialog publication-dialog"
        role="dialog"
        aria-label="Repeat publication"
        onClick={(e) => e.stopPropagation()}
      >
        <div class="info-dialog-header">
          <h3>Repeat publication — {taskID}/r{retryIndex}</h3>
          <button class="icon-btn" onClick={busy ? undefined : onClose} title="Close" disabled={busy}>✕</button>
        </div>

        {error && <div class="err">{error}</div>}
        {accepted && (
          <div class="publication-queued">
            <strong>Publication queued.</strong>{" "}
            {finished
              ? "All selected publications reached a terminal state."
              : "Waiting for the publication worker; no bytes have been copied by this request."}
          </div>
        )}

        <div class="publication-list">
          {publications.map((pub) => {
            const current = shown.find((p) => p.publication_id === pub.publication_id) ?? {
              publication_id: pub.publication_id,
              state: pub.publication_state,
              verification_outcome: pub.verification_outcome,
            };
            return (
              <label key={pub.publication_id} class="publication-row">
                <input
                  type="checkbox"
                  checked={selected.includes(pub.publication_id)}
                  disabled={busy || accepted !== null}
                  onChange={() => toggle(pub.publication_id)}
                />
                <span class="publication-name">{pub.publication_id}</span>
                <span class="publication-target">
                  {pub.archive_id ?? ""}/{pub.target_path ?? ""}
                </span>
                <span class={`publication-state state-${current.state}`}>
                  {current.state}
                  {current.verification_outcome
                    ? ` (${current.verification_outcome})`
                    : ""}
                </span>
              </label>
            );
          })}
        </div>

        {!accepted && (
          <>
            <label class="publication-field">
              Existing target policy
              <select
                aria-label="Existing target policy"
                value={policy}
                disabled={busy}
                onChange={(e) => setPolicy((e.target as HTMLSelectElement).value as OnExistingPolicy)}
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
                I understand that an existing target is preserved without byte verification
                (successful outcome will be <code>skipped_existing</code>).
              </label>
            )}

            <label class="publication-ack">
              <input
                type="checkbox"
                checked={force}
                disabled={busy}
                onChange={(e) => setForce((e.target as HTMLInputElement).checked)}
              />
              Force overwrite even when the target is a downstream input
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
            {accepted ? "Close" : "Cancel"}
          </button>
          {!accepted && (
            <button class="primary" onClick={submit} disabled={busy || selected.length === 0}>
              {busy ? "Queueing…" : "Queue publication"}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}