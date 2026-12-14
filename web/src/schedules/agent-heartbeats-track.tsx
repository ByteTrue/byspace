import { useCallback, useMemo } from "react";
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
import { Button } from "@/ui/button";
import { formatCadence } from "@/schedules/schedule-format";

interface AgentHeartbeatsProps {
  serverId: string;
  agentId: string;
}

export function AgentHeartbeatsTrack({ serverId, agentId }: AgentHeartbeatsProps) {
  const { t } = useTranslation();
  const runtime = getHostRuntimeStore();
  const host = useHosts().find((item) => item.serverId === serverId);
  const connected = useHostRuntimeIsConnected(serverId);
  const query = useFetchQuery({
    queryKey: [...schedulesQueryBaseKey, "host", serverId],
    enabled: connected && !!host,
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
  if (!connected || !host) return null;
  if (!unavailable && !count) return null;
  return (
    <ComposerTrackPill
      key={serverId + ":" + agentId}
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
            <Button
              type="button"
              variant="outline"
              size="xs"
              disabled={query.isFetching}
              onClick={retry}
            >
              {query.isFetching ? t("common.loading") : t("common.actions.retry")}
            </Button>
          </div>
        ) : (
          rows.map((row) => <HeartbeatRow key={row.id} heartbeat={row} />)
        )}
      </div>
    </ComposerTrackPill>
  );
}

function HeartbeatRow({ heartbeat }: { heartbeat: ScheduleSummary }) {
  const { t, i18n } = useTranslation();
  const { prompt, cadence, nextRunAt, status } = heartbeat;
  const timing =
    cadence.type === "cron"
      ? cadence.expression + " · " + (cadence.timezone ?? "UTC")
      : formatCadence(cadence);
  return (
    <ComposerTrackRow>
      <div className="min-w-0 flex-1 text-xs text-muted-foreground [overflow-wrap:anywhere]">
        <div className="whitespace-pre-wrap text-sm text-foreground">{prompt}</div>
        <div>{timing}</div>
        {status === "paused" && t("agentHeartbeats.paused")}
        {nextRunAt && (
          <div>
            {t("agentHeartbeats.nextRun")}{" "}
            <time dateTime={nextRunAt}>
              {new Date(nextRunAt).toLocaleString(i18n.language, {
                dateStyle: "medium",
                timeStyle: "short",
                timeZone: cadence.type === "cron" ? (cadence.timezone ?? "UTC") : undefined,
              })}
            </time>
          </div>
        )}
      </div>
    </ComposerTrackRow>
  );
}
