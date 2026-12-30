import { useMemo, useRef } from "react";
import { useFetchQuery } from "@/data/query";
import {
  getHostRuntimeStore,
  useHostRuntimeConnectionStatuses,
  useHosts,
} from "@/runtime/host-runtime";
import {
  fetchAggregatedSchedules,
  schedulesQueryBaseKey,
  type AggregateLoadState,
  type AggregatedSchedule,
  type ScheduleHostError,
  type ScheduleHostInput,
} from "@/schedules/aggregated-schedules";

export type {
  AggregateLoadState,
  AggregatedSchedule,
  ScheduleHostError,
} from "@/schedules/aggregated-schedules";

export function schedulesQueryKey(serverIds: readonly string[]) {
  return [...schedulesQueryBaseKey, [...serverIds].sort().join("|")] as const;
}

export interface UseSchedulesResult {
  loadState: AggregateLoadState<AggregatedSchedule>;
  hostErrors: ScheduleHostError[];
  isError: boolean;
  error: Error | null;
  refetch: () => void;
  isRefetching: boolean;
}

export function useSchedules(): UseSchedulesResult {
  const hosts = useHosts();
  const runtime = getHostRuntimeStore();
  const hostInputs = useMemo<ScheduleHostInput[]>(
    () => hosts.map((host) => ({ serverId: host.serverId, serverName: host.label })),
    [hosts],
  );
  const serverIds = useMemo(() => hostInputs.map((host) => host.serverId), [hostInputs]);
  const connectionStatuses = useHostRuntimeConnectionStatuses(serverIds);
  const connectionStatusKey = useMemo(
    () => serverIds.map((serverId) => connectionStatuses.get(serverId) ?? "connecting").join("|"),
    [connectionStatuses, serverIds],
  );

  // Retain ordinary rows only for the lifetime of this screen. A successful
  // online response (including an empty one) replaces that Host's snapshot.
  const previous = useRef<AggregatedSchedule[]>([]);
  const query = useFetchQuery({
    queryKey: [...schedulesQueryKey(serverIds), connectionStatusKey],
    queryFn: async ({ signal }) => {
      const result = await fetchAggregatedSchedules({ hosts: hostInputs, runtime });
      signal.throwIfAborted();
      const offline = previous.current.filter(
        ({ serverId, target }) =>
          target.type === "new-agent" &&
          connectionStatuses.has(serverId) &&
          connectionStatuses.get(serverId) !== "online",
      );
      previous.current = result.status === "loaded" ? [...result.data, ...offline] : offline;
      if (offline.length === 0) return result;
      return {
        status: "loaded" as const,
        data: previous.current,
        hostErrors: result.status === "loaded" ? result.hostErrors : [],
      };
    },
    dataShape: "list",
    staleTimeMs: 0,
    gcTime: 0,
  });

  let loadState: AggregateLoadState<AggregatedSchedule>;
  if (query.data?.status === "connecting") {
    loadState = { status: "connecting" };
  } else if (query.data?.status === "loaded") {
    const refreshing = query.isPlaceholderData || query.isFetching || query.isError;
    const data: AggregatedSchedule[] = [];
    for (const row of query.data.data) {
      if (!connectionStatuses.has(row.serverId)) continue;
      if (row.target.type === "agent") {
        data.push(row);
      } else if (connectionStatuses.get(row.serverId) !== "online") {
        data.push({ ...row, offline: true });
      } else {
        data.push(refreshing ? { ...row, nextRunAt: null } : row);
      }
    }
    loadState = { status: "loaded", data };
  } else {
    loadState = { status: "loading" };
  }

  return {
    loadState,
    hostErrors: query.data?.status === "loaded" ? query.data.hostErrors : [],
    isError: query.isError,
    error: query.error,
    refetch: () => {
      void query.refetch();
    },
    isRefetching: query.isRefetching,
  };
}
