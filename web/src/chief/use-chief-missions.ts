import type { ChiefRuntimeStatus, ChiefTriggerAction } from "@/protocol/messages";
import { useCallback, useEffect } from "react";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import {
  type ChiefTriggerResult,
  getChiefServerState,
  refreshChiefStatus,
  retainChiefSubscription,
  triggerChiefAction,
  useChiefStore,
} from "./chief-store";

export interface UseChiefStatusResult {
  status: ChiefRuntimeStatus | null;
  isLoading: boolean;
  error: string | null;
  refresh: () => Promise<ChiefRuntimeStatus | null>;
  trigger: (action: ChiefTriggerAction) => Promise<ChiefTriggerResult>;
}

export function useChiefStatus(options: {
  serverId: string;
  enabled?: boolean;
}): UseChiefStatusResult {
  const { serverId, enabled = true } = options;
  const connection = useHostRuntimeConnection(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);
  const serverState = useChiefStore((state) => getChiefServerState(state, serverId));

  useEffect(() => {
    if (!enabled || !serverId || !isConnected || !connection) return;
    return retainChiefSubscription(serverId, connection);
  }, [connection, enabled, isConnected, serverId]);

  const refresh = useCallback(async () => {
    if (!serverId || !connection) return null;
    return refreshChiefStatus(serverId, connection);
  }, [connection, serverId]);

  const trigger = useCallback(
    async (action: ChiefTriggerAction) => {
      if (!serverId) {
        return { accepted: false, error: "Missing server ID" };
      }
      return triggerChiefAction(serverId, connection, action);
    },
    [connection, serverId],
  );

  return {
    status: serverState.status,
    isLoading: serverState.isLoading,
    error: serverState.error,
    refresh,
    trigger,
  };
}
