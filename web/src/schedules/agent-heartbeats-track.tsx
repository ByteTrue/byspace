import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  ComposerTrackPill,
  ComposerTrackRow,
  type ComposerTrackPillSegment,
} from "@/composer/tracks";
import { useFetchQuery } from "@/data/query";
import type { ScheduleSummary } from "@/protocol/schedule/types";
import { getHostRuntimeStore, useHosts, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { fetchAggregatedSchedules, schedulesQueryBaseKey } from "@/schedules/aggregated-schedules";
import {
  confirmDialog,
  getPendingConfirmDialog,
  type PendingConfirmDialog,
} from "@/utils/confirm-dialog";
import { showAlert } from "@/platform/alert";
import { useScheduleMutations } from "@/schedules/use-schedule-mutations";
import { ScheduleFormSheet } from "@/schedules/schedule-form-sheet";
import { Button } from "@/ui/button";
import { formatHeartbeatInterval, formatHeartbeatNextRun } from "@/schedules/schedule-format";

type HeartbeatAction = "pause" | "resume" | "run";
interface HeartbeatFeedback {
  id: string;
  action: HeartbeatAction;
  state: "pending" | "failed" | "finished";
}

interface HeartbeatEdit {
  id: string;
}

interface PendingRemoval {
  id: string;
  dialog: PendingConfirmDialog;
}

interface AgentHeartbeatsProps {
  serverId: string;
  agentId: string;
}

export function AgentHeartbeatsTrack(props: AgentHeartbeatsProps) {
  const connected = useHostRuntimeIsConnected(props.serverId);
  if (!connected) return null;
  return <ConversationHeartbeats key={props.serverId + ":" + props.agentId} {...props} />;
}

function ConversationHeartbeats({ serverId, agentId }: AgentHeartbeatsProps) {
  const { t } = useTranslation();
  const runtime = getHostRuntimeStore();
  const host = useHosts().find((item) => item.serverId === serverId);
  const query = useFetchQuery({
    queryKey: [...schedulesQueryBaseKey, "host", serverId],
    enabled: !!host,
    dataShape: "value",
    staleTimeMs: 0,
    // Schedule changes from other clients have no push event, even for the first Heartbeat.
    refetchInterval: 10_000,
    retry: false,
    queryFn: () =>
      fetchAggregatedSchedules({
        hosts: host ? [{ serverId, serverName: host.label }] : [],
        runtime,
      }),
  });
  const { refetch } = query;
  const retry = useCallback(() => void refetch(), [refetch]);
  const retrying = query.isPending && query.errorUpdatedAt > 0;
  const unavailable = query.isError || retrying;
  const schedules = query.data?.status === "loaded" ? query.data.data : [];
  const rows = schedules.filter(
    ({ target, status }) =>
      target.type === "agent" && target.agentId === agentId && status !== "completed",
  );
  const count = rows.length;
  const segments = useMemo<ComposerTrackPillSegment[]>(() => {
    if (unavailable) return [{ bucket: "failed", text: t("agentHeartbeats.unavailable") }];
    const key = count === 1 ? "agentHeartbeats.one" : "agentHeartbeats.many";
    return [{ bucket: null, text: t(key, { count }) }];
  }, [count, t, unavailable]);
  const fetching = query.isFetching;
  const [editSession, setEditSession] = useState<HeartbeatEdit | null>(null);
  const edit = useCallback((id: string) => setEditSession({ id }), []);
  // A save can finish after dismissal and even after reopening the same Heartbeat.
  const close = useCallback(() => {
    setEditSession((current) => (current === editSession ? null : current));
  }, [editSession]);
  const [removing, setRemoving] = useState<PendingRemoval | null>(null);
  // The global confirmation outlives its popover. Cancel only this conversation's request.
  const activeDialog =
    host && rows.some((row) => row.id === removing?.id) ? removing?.dialog : null;
  useEffect(() => () => activeDialog?.settle(false), [activeDialog]);
  const { deleteSchedule, isDeleting, pauseSchedule, resumeSchedule, runScheduleNow } =
    useScheduleMutations({ serverId });
  // Keep the result on this conversation when the panel closes during a run.
  const [feedback, setFeedback] = useState<HeartbeatFeedback | null>(null);
  const perform = useCallback(
    async (id: string, action: HeartbeatAction) => {
      setFeedback({ id, action, state: "pending" });
      try {
        switch (action) {
          case "pause":
            await pauseSchedule(id);
            break;
          case "resume":
            await resumeSchedule(id);
            break;
          case "run":
            await runScheduleNow(id, agentId);
            break;
        }
        setFeedback(action === "run" ? { id, action, state: "finished" } : null);
      } catch {
        setFeedback({ id, action, state: "failed" });
      }
    },
    [agentId, pauseSchedule, resumeSchedule, runScheduleNow],
  );
  const remove = useCallback(
    async ({ id, prompt }: ScheduleSummary) => {
      const confirmation = confirmDialog({
        title: t("agentHeartbeats.confirmRemove"),
        message: prompt,
        confirmLabel: t("agentHeartbeats.remove"),
        destructive: true,
      });
      const dialog = getPendingConfirmDialog();
      if (dialog) setRemoving({ id, dialog });
      const confirmed = await confirmation;
      setRemoving(null);
      if (!confirmed) return;
      try {
        await deleteSchedule(id);
      } catch (error) {
        console.error("[heartbeats] Removal failed", error);
        showAlert(t("agentHeartbeats.removeFailed"));
      }
    },
    [deleteSchedule, t],
  );
  if (!host || (!unavailable && !count)) return null;
  const editing = rows.find((row) => row.id === editSession?.id);
  return (
    <>
      <ComposerTrackPill
        segments={segments}
        panelTitle={t("agentHeartbeats.title")}
        testID="agent-heartbeats"
      >
        <div className="w-96 max-w-[calc(100vw-2rem)]">
          {unavailable ? (
            <div className="flex items-center gap-2 px-3 py-2 text-sm">
              <span role="alert" className="min-w-0 flex-1">
                {t("agentHeartbeats.loadFailed")}
              </span>
              <Button type="button" variant="outline" size="xs" disabled={fetching} onClick={retry}>
                {fetching ? t("common.loading") : t("common.actions.retry")}
              </Button>
            </div>
          ) : (
            rows.map((row) => (
              <HeartbeatRow
                key={row.id}
                heartbeat={row}
                onEdit={edit}
                onRemove={remove}
                disabled={isDeleting}
                onAction={perform}
                pending={feedback?.state === "pending"}
                feedback={feedback?.id === row.id ? feedback : null}
              />
            ))
          )}
        </div>
      </ComposerTrackPill>
      <ScheduleFormSheet
        mode="edit"
        serverId={serverId}
        schedule={editing}
        visible={!!editing}
        onClose={close}
      />
    </>
  );
}

function HeartbeatRow({
  heartbeat,
  onEdit,
  onRemove,
  disabled,
  feedback,
  pending,
  onAction,
}: {
  heartbeat: ScheduleSummary;
  onEdit: (id: string) => void;
  onRemove: (row: ScheduleSummary) => Promise<void>;
  disabled: boolean;
  feedback: HeartbeatFeedback | null;
  pending: boolean;
  onAction: (id: string, action: HeartbeatAction) => Promise<void>;
}) {
  const remove = useCallback(() => void onRemove(heartbeat), [heartbeat, onRemove]);
  const edit = useCallback(() => onEdit(heartbeat.id), [heartbeat.id, onEdit]);
  const { t } = useTranslation();
  const { prompt, cadence, nextRunAt, status } = heartbeat;
  const paused = status === "paused";
  const blocked = disabled || pending;
  const run = useCallback(() => void onAction(heartbeat.id, "run"), [heartbeat.id, onAction]);
  const toggle = useCallback(
    () => void onAction(heartbeat.id, paused ? "resume" : "pause"),
    [heartbeat.id, onAction, paused],
  );
  const toggleLabel = paused ? t("agentHeartbeats.resume") : t("agentHeartbeats.pause");
  const running = feedback?.state === "pending" && feedback.action === "run";
  const toggling = feedback?.state === "pending" && feedback.action !== "run";
  let timeZone: string | undefined;
  let timing: string;
  if (cadence.type === "cron") {
    timeZone = cadence.timezone ?? "UTC";
    timing = cadence.expression + " · " + timeZone;
  } else {
    timing = formatHeartbeatInterval(cadence.everyMs);
  }
  return (
    <ComposerTrackRow>
      <div className="min-w-0 flex-1 text-xs text-muted-foreground [overflow-wrap:anywhere]">
        <div className="whitespace-pre-wrap text-sm text-foreground">{prompt}</div>
        <div>{timing}</div>
        {status === "paused" && t("agentHeartbeats.paused")}
        {!paused && nextRunAt && (
          <div>
            {t("agentHeartbeats.nextRun")}{" "}
            <time dateTime={nextRunAt}>{formatHeartbeatNextRun(nextRunAt, timeZone)}</time>
          </div>
        )}
        {feedback?.state === "failed" && (
          <div role="alert" className="text-destructive">
            {feedback.action === "run"
              ? t("agentHeartbeats.runUnconfirmed")
              : t("agentHeartbeats.changeFailed")}
          </div>
        )}
        {feedback?.state === "finished" && <div role="status">{t("agentHeartbeats.finished")}</div>}
        <div className="mt-1 flex flex-wrap gap-1">
          <Button type="button" variant="outline" size="xs" disabled={blocked} onClick={run}>
            {running ? t("agentHeartbeats.running") : t("agentHeartbeats.run")}
          </Button>
          <Button type="button" variant="outline" size="xs" disabled={blocked} onClick={toggle}>
            {toggling ? t("agentHeartbeats.changing") : toggleLabel}
          </Button>
          <Button type="button" variant="outline" size="xs" disabled={blocked} onClick={edit}>
            {t("agentHeartbeats.edit")}
          </Button>
          <Button type="button" variant="outline" size="xs" disabled={disabled} onClick={remove}>
            {t("agentHeartbeats.remove")}
          </Button>
        </div>
      </div>
    </ComposerTrackRow>
  );
}
