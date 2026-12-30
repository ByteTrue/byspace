import { useCallback, useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";
import type { ConfigWriteOptions } from "@/daemon/daemon-connection";
import { useReplicaQuery } from "@/data/query";
import { daemonConfigQueryKey } from "@/data/daemon-config";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";

type ProviderEdit = NonNullable<ConfigWriteOptions["providerEdit"]>;

interface UseDaemonConfigResult {
  config: MutableDaemonConfig | null;
  readError: Error | null;
  isLoading: boolean;
  isFetching: boolean;
  refetchConfig: () => Promise<void>;
  patchConfig: (
    patch: MutableDaemonConfigPatch,
    providerEdit?: ProviderEdit,
  ) => Promise<MutableDaemonConfig>;
}

export function useDaemonConfig(serverId: string | null): UseDaemonConfigResult {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const connection = useHostRuntimeConnection(serverId ?? "");
  const isConnected = useHostRuntimeIsConnected(serverId ?? "");
  const queryKey = useMemo(() => daemonConfigQueryKey(serverId), [serverId]);

  const configQuery = useReplicaQuery({
    queryKey,
    enabled: Boolean(serverId && connection && isConnected),
    pushEvent: "status:daemon_config_changed",
    queryFn: async () => {
      if (!connection) {
        throw new Error(t("workspace.terminal.hostDisconnected"));
      }
      const result = await connection.getDaemonConfig();
      return result.config;
    },
  });

  const patchConfig = useCallback(
    async (patch: MutableDaemonConfigPatch, providerEdit?: ProviderEdit) => {
      if (!connection) {
        throw new Error(t("workspace.terminal.hostDisconnected"));
      }
      const result = await connection.patchDaemonConfig(patch, undefined, { providerEdit });
      queryClient.setQueryData(queryKey, result.config);
      return result.config;
    },
    [connection, queryClient, queryKey, t],
  );

  const { refetch } = configQuery;
  const refetchConfig = useCallback(async () => {
    await refetch();
  }, [refetch]);

  return {
    config: configQuery.data ?? null,
    readError: configQuery.error ?? null,
    isLoading: configQuery.isLoading,
    isFetching: configQuery.isFetching,
    refetchConfig,
    patchConfig,
  };
}
