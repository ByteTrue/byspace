import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { ChiefRuntimeStatus, ChiefTriggerAction } from "@/protocol/messages";
import { create } from "zustand";

export type ChiefStatusPayload = ChiefRuntimeStatus;

export type ChiefDaemonConnection = Pick<
  DaemonConnection,
  "getChiefStatus" | "triggerChief" | "on"
>;

export interface ChiefServerStatusState {
  status: ChiefRuntimeStatus | null;
  isLoading: boolean;
  error: string | null;
  hydrated: boolean;
}

export interface ChiefStoreState {
  byServerId: Record<string, ChiefServerStatusState>;
  setServerLoading: (serverId: string, isLoading: boolean) => void;
  setServerStatus: (
    serverId: string,
    status: ChiefRuntimeStatus | null,
    error?: string | null,
  ) => void;
  clearServer: (serverId: string) => void;
  clearAll: () => void;
}

const DEFAULT_SERVER_STATE: ChiefServerStatusState = {
  status: null,
  isLoading: false,
  error: null,
  hydrated: false,
};

export const useChiefStore = create<ChiefStoreState>((set) => ({
  byServerId: {},
  setServerLoading: (serverId, isLoading) =>
    set((state) => {
      const current = state.byServerId[serverId] ?? DEFAULT_SERVER_STATE;
      return {
        byServerId: {
          ...state.byServerId,
          [serverId]: {
            ...current,
            isLoading,
          },
        },
      };
    }),
  setServerStatus: (serverId, status, error = null) =>
    set((state) => ({
      byServerId: {
        ...state.byServerId,
        [serverId]: {
          status,
          isLoading: false,
          error,
          hydrated: true,
        },
      },
    })),
  clearServer: (serverId) =>
    set((state) => {
      const next = { ...state.byServerId };
      delete next[serverId];
      return { byServerId: next };
    }),
  clearAll: () => set({ byServerId: {} }),
}));

export function getChiefServerState(
  state: ChiefStoreState,
  serverId: string,
): ChiefServerStatusState {
  return state.byServerId[serverId] ?? DEFAULT_SERVER_STATE;
}

export async function refreshChiefStatus(
  serverId: string,
  connection: ChiefDaemonConnection | null,
): Promise<ChiefRuntimeStatus | null> {
  if (!connection) {
    return null;
  }
  const store = useChiefStore.getState();
  store.setServerLoading(serverId, true);
  try {
    const response = await connection.getChiefStatus();
    store.setServerStatus(serverId, response.status, response.error ?? null);
    return response.status;
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    store.setServerStatus(serverId, store.byServerId[serverId]?.status ?? null, message);
    return null;
  }
}

export interface ChiefTriggerResult {
  accepted: boolean;
  status?: ChiefRuntimeStatus | null;
  message?: string | null;
  error?: string | null;
}

export async function triggerChiefAction(
  serverId: string,
  connection: ChiefDaemonConnection | null,
  action: ChiefTriggerAction,
): Promise<ChiefTriggerResult> {
  if (!connection) {
    return { accepted: false, error: "Not connected" };
  }
  const res = await connection.triggerChief({ action });
  if (res.status) {
    useChiefStore.getState().setServerStatus(serverId, res.status, res.error ?? null);
  } else {
    void refreshChiefStatus(serverId, connection);
  }
  return {
    accepted: res.accepted,
    status: res.status ?? null,
    message: res.message,
    error: res.error,
  };
}

const activeSubscriptions = new Map<
  string,
  { count: number; connection: ChiefDaemonConnection; unsubscribe: () => void }
>();

export function retainChiefSubscription(
  serverId: string,
  connection: ChiefDaemonConnection | null,
): () => void {
  if (!connection) {
    return () => {};
  }
  const existing = activeSubscriptions.get(serverId);
  if (existing && existing.connection === connection) {
    existing.count += 1;
    return () => releaseChiefSubscription(serverId);
  }
  if (existing) {
    existing.unsubscribe();
    activeSubscriptions.delete(serverId);
  }

  const unsubscribe = connection.on("chief.status.update", (event) => {
    useChiefStore.getState().setServerStatus(serverId, event.payload.status, null);
  });

  activeSubscriptions.set(serverId, { count: 1, connection, unsubscribe });
  void refreshChiefStatus(serverId, connection);

  return () => releaseChiefSubscription(serverId);
}

function releaseChiefSubscription(serverId: string) {
  const entry = activeSubscriptions.get(serverId);
  if (!entry) return;
  entry.count -= 1;
  if (entry.count <= 0) {
    entry.unsubscribe();
    activeSubscriptions.delete(serverId);
  }
}
