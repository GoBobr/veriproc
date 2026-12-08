import { useState } from "preact/hooks";
import { ContextMenu, type ContextMenuItem } from "./ContextMenu";
import { SubmitDialog } from "./SubmitDialog";
import { PushDownstreamDialog } from "./PushDownstreamDialog";
import { DeleteDialog } from "./DeleteDialog";
import { useAuth } from "../state/auth";
import { taskHref, stationHref } from "../state/router";
import type { DashboardSlot, DashboardStationRow } from "../api/types";

interface Props {
  instanceID: string;
  row: DashboardStationRow;
  onChanged: () => void;
}

interface MenuState {
  x: number;
  y: number;
  items: ContextMenuItem[];
}

// A task-only occupant has neither run_id nor retry_index on the wire.
// Real r0 runs have an explicit retry_index=0 and supersede task-only
// occupancy even if an upstream omits the internal run_id.
function isTaskOnly(slot: DashboardSlot): boolean {
  return !!slot.task_id && !slot.run_id && slot.retry_index === undefined;
}

// Legacy servers may omit retry_index=0 for a real r0, but such a slot still
// has run_id. Only call this after isTaskOnly has established run identity.
function runRetryIndex(slot: DashboardSlot): number {
  return slot.retry_index ?? 0;
}

// StationRow renders the operational dashboard row: fixed-width label,
// horizontal slot strip, and per-interval success/failure counters.
export function StationRow({ instanceID, row, onChanged }: Props) {
  const { session, client } = useAuth();
  const [menu, setMenu] = useState<MenuState | null>(null);
  const [showSubmit, setShowSubmit] = useState(false);
  const [pushTask, setPushTask] = useState<{ taskID: string; targetStationID: string; force: boolean } | null>(null);
  const [deleteTaskID, setDeleteTaskID] = useState<string | null>(null);
  const isOperator = session?.role === "operator";
  // The server may send null for a collection; normalize once so every use
  // below (rendering and menu construction) is null-safe.
  const slots = row.slots ?? [];

  const onLabelContext = (e: MouseEvent) => {
    e.preventDefault();
    const items: ContextMenuItem[] = [];
    if (isOperator) {
      if (row.paused) {
        items.push({
          label: "Unpause station",
          onClick: () => {
            void client.unpauseStation(instanceID, row.station_id).then(onChanged);
          },
        });
      } else {
        items.push({
          label: "Pause station",
          onClick: () => {
            void client.pauseStation(instanceID, row.station_id).then(onChanged);
          },
        });
      }
      items.push({
        label: "Submit task…",
        onClick: () => setShowSubmit(true),
      });
      // Cancel-all sweeps real non-terminal runs only. Accepted no-run
      // occupancy contributes to queued_count but must not advertise a
      // cancel action that would have nothing to cancel.
      const hasCancellableRun = slots.some(
        (slot) =>
          !!slot.task_id &&
          !isTaskOnly(slot) &&
          (slot.kind === "running" || slot.kind === "queued")
      );
      if (hasCancellableRun) {
        items.push({
          label: "Cancel all running",
          onClick: () => {
            void client
              .cancelAllRuns(instanceID, row.station_id)
              .then(onChanged)
              .catch(() => {}); // gateway errors surface via health refresh
          },
        });
      }
      if (row.counts.failure > 0 || slots.some((slot) => slot.kind === "failed" || slot.kind === "cancelled")) {
        items.push({
          label: "Hide all failed",
          onClick: () => {
            void client.hideStationFailures(instanceID, row.station_id).then(onChanged);
          },
        });
      }
      items.push({
        label: "Show all hidden",
        onClick: () => {
          void client.unhideStation(instanceID, row.station_id).then(onChanged);
        },
      });
    } else {
      items.push({ label: "Read-only (viewer)", onClick: () => {}, disabled: true });
    }
    setMenu({ x: e.clientX, y: e.clientY, items });
  };

  const onSlotContext = (e: MouseEvent, slot: DashboardSlot) => {
    e.preventDefault();
    if (slot.kind === "empty" || !slot.task_id) return;
    const taskOnly = isTaskOnly(slot);
    const items: ContextMenuItem[] = [];
    if (!isOperator) {
      items.push({ label: "Read-only (viewer)", onClick: () => {}, disabled: true });
    } else {
      // Delete is offered for every non-empty box regardless of run state:
      // the console relay cancels non-terminal runs before deleting.
      items.push({
        label: "Delete task…",
        onClick: () => setDeleteTaskID(slot.task_id!),
      });
      // A held task has no run to cancel. Retry is valid for failed tasks
      // that failed before run creation, but not for an accepted task that
      // should remain queued.
      if (!taskOnly && (slot.kind === "running" || slot.kind === "queued")) {
        items.push({
          label: "Cancel run",
          onClick: () => {
            void client
              .cancelRun(instanceID, slot.task_id!, runRetryIndex(slot))
              .then(onChanged);
          },
        });
      }
      if (slot.kind === "failed" || slot.kind === "cancelled") {
        items.push({
          label: "Retry task",
          onClick: () => {
            void client.retryTask(instanceID, slot.task_id!).then(onChanged);
          },
        });
      }
      if (slot.kind === "failed" || slot.kind === "cancelled" || slot.kind === "completed") {
        items.push({
          label: "Hide from view",
          onClick: () => {
            // Both paths only acknowledge dashboard visibility locally;
            // neither mutates upstream task or run state.
            void (taskOnly
              ? client.hideTaskOnly(instanceID, slot.task_id!, row.station_id)
              : client.hideRun(instanceID, slot.task_id!, runRetryIndex(slot), row.station_id)
            ).then(onChanged);
          },
        });
      }
      // Per-downstream-station push actions derived from station definition.
      for (const targetID of (row.downstream ?? [])) {
        const tid = slot.task_id!;
        items.push({
          label: `Push to ${targetID}`,
          onClick: () => setPushTask({ taskID: tid, targetStationID: targetID, force: false }),
        });
        items.push({
          label: `Push to ${targetID} (force)`,
          onClick: () => setPushTask({ taskID: tid, targetStationID: targetID, force: true }),
        });
      }
    }
    items.push({
      label: "Open task page",
      onClick: () => {
        location.hash = taskOnly
          ? taskHref(instanceID, slot.task_id!)
          : taskHref(instanceID, slot.task_id!, runRetryIndex(slot));
      },
    });
    setMenu({ x: e.clientX, y: e.clientY, items });
  };

  const onSlotClick = (slot: DashboardSlot) => {
    if (slot.kind === "empty" || !slot.task_id) return;
    window.open(
      isTaskOnly(slot)
        ? taskHref(instanceID, slot.task_id)
        : taskHref(instanceID, slot.task_id, runRetryIndex(slot)),
      "_blank"
    );
  };

  return (
    <div class="station-row" data-station={row.station_id} data-paused={row.paused ? "true" : undefined}>
      <div
        class="station-label"
        onContextMenu={onLabelContext}
        onClick={() => window.open(stationHref(instanceID, row.station_id), "_blank")}
        title={`${row.station_name || row.station_id} — click to open station view`}
      >
        {row.station_name || row.station_id}
        {row.paused && <span class="paused-badge">PAUSED</span>}
      </div>
      <div class="slot-strip">
        {slots.map((s, i) => {
          const taskOnly = isTaskOnly(s);
          const title = !s.task_id
            ? "empty"
            : taskOnly
              ? `${s.kind}: ${s.task_id} (no run yet)`
              : `${s.kind}: ${s.task_id} r${runRetryIndex(s)}`;
          return (
            <button
              key={i}
              class="slot"
              data-kind={s.kind}
              data-task={s.task_id || ""}
              data-task-only={taskOnly ? "true" : undefined}
              title={title}
              onClick={() => onSlotClick(s)}
              onContextMenu={(e) => onSlotContext(e, s)}
              aria-label={s.task_id ? `${s.kind} ${s.task_id}${taskOnly ? " no run" : ""}` : "empty slot"}
            />
          );
        })}
        {row.overflow > 0 && <span class="slot-overflow">+{row.overflow}</span>}
      </div>
      <div class="counters">
        <span class="succ">✓ {row.counts.success}</span>{" "}
        <span class="fail">✗ {row.counts.failure}</span>
      </div>
      {menu && <ContextMenu {...menu} onClose={() => setMenu(null)} />}
      {showSubmit && (
        <SubmitDialog
          stationID={row.station_id}
          onClose={() => setShowSubmit(false)}
          onSubmit={async (body) => {
            await client.submitTask(instanceID, row.station_id, body);
            onChanged();
          }}
        />
      )}
      {pushTask && (
        <PushDownstreamDialog
          instanceID={instanceID}
          taskID={pushTask.taskID}
          targetStationID={pushTask.targetStationID}
          defaultForce={pushTask.force}
          onClose={() => setPushTask(null)}
          onSubmit={async (stationID, body) => {
            await client.submitTask(instanceID, stationID, body);
            onChanged();
          }}
        />
      )}
      {deleteTaskID && (
        <DeleteDialog
          instanceID={instanceID}
          targets={[{ taskID: deleteTaskID }]}
          onClose={() => setDeleteTaskID(null)}
          onDone={onChanged}
        />
      )}
    </div>
  );
}
