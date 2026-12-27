import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { McpHubConfigPayload } from "@/protocol/mcp-hub/rpc-schemas";
import { useFetchQuery } from "@/data/query";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { mcpHubFormLoad, openMcpHubForm } from "./form-model";

// Binds the MCP Hub form model to one host: the config fetch feeds its load state, and save sends
// the model's update and hands the answer back to it.
export function useMcpHubForm(serverId: string) {
  const queryClient = useQueryClient();
  const connection = useHostRuntimeConnection(serverId)?.mcp ?? null;
  const connected = useHostRuntimeIsConnected(serverId);
  const queryKey = useMemo(() => ["host", serverId, "mcp-hub-config"] as const, [serverId]);
  const query = useFetchQuery<McpHubConfigPayload, Error>({
    queryKey,
    queryFn: () => {
      if (!connection) throw new Error("MCP Hub config fetch without a host connection");
      return connection.getMcpHubConfig();
    },
    enabled: connection !== null && connected,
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
    if (!connection) {
      model.applySaveFailed("unreachable");
      return;
    }
    let payload: McpHubConfigPayload;
    try {
      payload = await connection.setMcpHubConfig(update);
    } catch (error) {
      // The daemon connection fails a request it got no answer to (dropped connection, timeout) with
      // an Error; anything else is a bug and propagates.
      if (!(error instanceof Error)) throw error;
      console.warn("[mcp-hub] save got no answer", error);
      model.applySaveFailed("unreachable");
      return;
    }
    model.applySaved(payload);
    if (payload.status === "ok") {
      // A later refetch must find what was saved, not reseed the form from the old answer.
      queryClient.setQueryData(queryKey, payload);
    }
  }, [connection, model, queryClient, queryKey]);

  return { model, state, save };
}
