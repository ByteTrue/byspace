import type { ChiefRuntimeStatus, ChiefTriggerAction } from "@bytetrue/protocol/messages";
import { useCallback, useEffect } from "react";
import { useHostRuntimeClient, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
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
  const client = useHostRuntimeClient(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);
  const serverState = useChiefStore((state) => getChiefServerState(state, serverId));

  useEffect(() => {
    if (!enabled || !serverId || !isConnected || !client) return;
    return retainChiefSubscription(serverId, client);
  }, [client, enabled, isConnected, serverId]);

  const refresh = useCallback(async () => {
    if (!serverId || !client) return null;
    return refreshChiefStatus(serverId, client);
  }, [client, serverId]);

  const trigger = useCallback(
    async (action: ChiefTriggerAction) => {
      if (!serverId) {
        return { accepted: false, error: "Missing server ID" };
      }
      return triggerChiefAction(serverId, client, action);
    },
    [client, serverId],
  );

  return {
    status: serverState.status,
    isLoading: serverState.isLoading,
    error: serverState.error,
    refresh,
    trigger,
  };
}
