import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { McpHubConfigPayload } from "@/protocol/mcp-hub/rpc-schemas";
import { useFetchQuery } from "@/data/query";
import { useHostRuntimeClient, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { mcpHubFormLoad, openMcpHubForm } from "./mcp-hub-form-model";

// Binds the MCP Hub form model to one host: the config fetch feeds its load state, and save sends
// the model's update and hands the answer back to it.
export function useMcpHubForm(serverId: string) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const client = useHostRuntimeClient(serverId);
  const connected = useHostRuntimeIsConnected(serverId);
  const queryKey = useMemo(() => ["host", serverId, "mcp-hub-config"] as const, [serverId]);
  const query = useFetchQuery<McpHubConfigPayload, Error>({
    queryKey,
    queryFn: () => {
      if (!client) throw new Error(t("settings.mcpHub.unavailable"));
      return client.getMcpHubConfig();
    },
    enabled: client !== null && connected,
    retry: false,
    dataShape: "value",
    staleTimeMs: 0,
  });
  const [model] = useState(() => openMcpHubForm());

  useEffect(() => {
    return () => {
      model.close();
    };
  }, [model]);

  useEffect(() => {
    model.applyLoad(mcpHubFormLoad({ connected, data: query.data, error: query.error }));
  }, [model, connected, query.data, query.error]);

  const state = useSyncExternalStore(model.subscribe, model.getState);

  const save = useCallback(async () => {
    const update = model.startSave();
    if (!update) return;
    if (!client) {
      model.applySaveFailed(t("settings.mcpHub.unavailable"));
      return;
    }
    try {
      const payload = await client.setMcpHubConfig(update);
      model.applySaved(payload);
      if (payload.config) {
        // A later refetch must find what was saved, not reseed the form from the old answer.
        queryClient.setQueryData(queryKey, payload);
      }
    } catch (error) {
      model.applySaveFailed(error instanceof Error ? error.message : String(error));
    }
  }, [client, model, queryClient, queryKey, t]);

  return { model, state, save };
}
