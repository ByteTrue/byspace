import { useMemo } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { useFetchQuery } from "@/data/query";
import {
  useHostRuntimeConnection,
  useHostRuntimeIsConnected,
  useHostRuntimeConnectionEpoch,
} from "@/runtime/host-runtime";
import localStorageAsync from "@/platform/local-storage-async";
import { readValidatedJson } from "@/storage/validated-storage";
import { scopedUsageReports } from "./account-usage-refresh";

const hiddenSchema = z.array(z.string());

export function useAccountReports(serverId: string) {
  const connected = useHostRuntimeIsConnected(serverId);
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const connection = useHostRuntimeConnection(serverId);
  const queryKey = useMemo(
    () => ["host", serverId, "provider-account-usage", epoch, null] as const,
    [serverId, epoch],
  );
  const query = useFetchQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      if (!connection) throw new Error("Host connection is unavailable");
      const result = await connection.listProviderAccountUsage();
      signal.throwIfAborted();
      return scopedUsageReports(result, serverId);
    },
    enabled: connected && connection !== null,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  return {
    query,
    connected,
    reports: connected && connection && query.isSuccess ? query.data : [],
  };
}

function visibilityStorageKey(serverId: string, id: string) {
  return `@byspace:usage-hidden:${serverId}:${id}`;
}

export function visibilityOptions(serverId: string, id: string) {
  return {
    queryKey: ["usage-visibility", serverId, id],
    queryFn: async () =>
      (await readValidatedJson(
        localStorageAsync,
        visibilityStorageKey(serverId, id),
        hiddenSchema,
      )) ?? [],
    dataShape: "value" as const,
    staleTimeMs: 60_000,
  };
}

export function useSetUsageVisibility(serverId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, visible }: { id: string; visible: boolean }) => {
      const hidden = visible ? [] : [id];
      await localStorageAsync.setItem(visibilityStorageKey(serverId, id), JSON.stringify(hidden));
      return hidden;
    },
    onSuccess: (hidden, { id }) =>
      queryClient.setQueryData(visibilityOptions(serverId, id).queryKey, hidden),
  });
}
