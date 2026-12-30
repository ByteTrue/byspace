import { useCallback, useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { AgentProfile, MutableDaemonConfig } from "@/protocol/messages";
import { canManageDaemon } from "@/devices/access-model";
import {
  getHostRuntimeStore,
  isHostRuntimeConnected,
  useHostRuntimeSnapshot,
} from "@/runtime/host-runtime";
import { DaemonRpcError } from "@/rpc/error";
import { daemonConfigQueryKey } from "@/data/daemon-config";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useSessionStore } from "@/stores/session-store";
import {
  createAgentProfileWriteQueue,
  removeAgentProfileById,
  type AgentProfileListUpdater,
} from "./profile-write-queue";

const sharedProfileWriteQueue = createAgentProfileWriteQueue();

export { removeAgentProfileById };
export type { AgentProfileListUpdater };

export interface UseAgentProfilesResult {
  /** `null` until the daemon config has arrived. */
  profiles: AgentProfile[] | null;
  /** False while disconnected. */
  isSupported: boolean;
  /** Writes the whole list; there is no per-profile RPC. */
  saveProfiles: (next: AgentProfile[]) => Promise<void>;
  /**
   * Applies a serialized mutation against the latest host profile list so
   * overlapping writes compose instead of overwriting each other.
   */
  mutateProfiles: (updater: AgentProfileListUpdater) => Promise<AgentProfile[] | null>;
  mutateSettingsProfiles: (updater: AgentProfileListUpdater) => Promise<AgentProfile[] | null>;
  settings: {
    canView: boolean;
    canManage: boolean;
    ready: boolean;
    inaccessible: boolean;
    loading: boolean;
    readError: Error | null;
    retry: () => Promise<void>;
  };
}

function isConfigReadDenied(error: Error | null): boolean {
  return (
    error instanceof DaemonRpcError &&
    (error.code === "permission_denied" ||
      error.code === "access_denied" ||
      error.detail === "Permission denied for daemon.config.get.request")
  );
}

export function useAgentProfiles(serverId: string | null): UseAgentProfilesResult {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { config, patchConfig, readError, isLoading, refetchConfig } = useDaemonConfig(serverId);
  const runtime = useHostRuntimeSnapshot(serverId ?? "");
  const serverInfo = useSessionStore((state) => state.sessions[serverId ?? ""]?.serverInfo);
  const permissions = serverInfo?.permissions;
  const connected = isHostRuntimeConnected(runtime);
  const reason = runtime?.helloRejection?.reason;
  const inaccessible =
    reason === "account_revoked" ||
    reason === "invalid_credential" ||
    permissions?.includes("daemon.read") === false ||
    isConfigReadDenied(readError);
  const canView = !inaccessible;
  const canManage = Boolean(serverInfo) && canView && canManageDaemon(permissions);
  const queryKey = useMemo(() => daemonConfigQueryKey(serverId), [serverId]);
  const isSupported = Boolean(serverInfo);

  const mutateProfiles = useCallback(
    async (updater: AgentProfileListUpdater): Promise<AgentProfile[] | null> => {
      if (!serverId) {
        return null;
      }
      return sharedProfileWriteQueue.enqueue(serverId, {
        readCurrent: () => {
          const cached = queryClient.getQueryData<MutableDaemonConfig>(queryKey);
          return cached ? (cached.agentProfiles ?? []) : null;
        },
        write: async (next) => {
          const updated = await patchConfig({ agentProfiles: next });
          if (!updated) {
            throw new Error(t("workspace.terminal.hostDisconnected"));
          }
          return updated.agentProfiles ?? next;
        },
        updater,
      });
    },
    [patchConfig, queryClient, queryKey, serverId, t],
  );

  // The Settings editor revalidates the active host and reads the authoritative roster
  // at the head of the same queue used by the existing picker.
  const mutateSettingsProfiles = useCallback(
    async (updater: AgentProfileListUpdater) => {
      if (!serverId || !runtime?.daemonConnection || !canManage) return null;
      const { daemonConnection: connection, connectionEpoch } = runtime;
      const stillAuthorized = () => {
        const latest = getHostRuntimeStore().getSnapshot(serverId);
        const info = useSessionStore.getState().sessions[serverId]?.serverInfo;
        return (
          latest?.daemonConnection === connection &&
          latest.connectionEpoch === connectionEpoch &&
          connection.getConnectionState().status === "connected" &&
          isHostRuntimeConnected(latest) &&
          Boolean(info) &&
          info?.permissions?.includes("daemon.read") !== false &&
          canManageDaemon(info?.permissions)
        );
      };
      const requireConnection = () => {
        if (!stillAuthorized()) throw new Error(t("workspace.terminal.hostDisconnected"));
      };
      try {
        return await sharedProfileWriteQueue.enqueue(serverId, {
          readCurrent: async () => {
            requireConnection();
            const { config: current } = await connection.getDaemonConfig();
            requireConnection();
            return current.agentProfiles ?? [];
          },
          write: async (next, previous) => {
            requireConnection();
            const { config: updated } = await connection.patchDaemonConfig(
              { agentProfiles: next },
              undefined,
              { previousAgentProfiles: [...previous] },
            );
            requireConnection();
            await queryClient.invalidateQueries({ queryKey });
            requireConnection();
            return updated.agentProfiles ?? [];
          },
          updater,
        });
      } catch (error) {
        if (stillAuthorized()) void queryClient.invalidateQueries({ queryKey });
        throw error;
      }
    },
    [canManage, queryClient, queryKey, runtime, serverId, t],
  );

  const saveProfiles = useCallback(
    async (next: AgentProfile[]) => {
      await mutateProfiles(() => next);
    },
    [mutateProfiles],
  );

  return {
    profiles: config ? (config.agentProfiles ?? []) : null,
    isSupported,
    saveProfiles,
    mutateProfiles,
    mutateSettingsProfiles,
    settings: {
      canView,
      canManage,
      ready: connected && Boolean(serverInfo) && canView && config !== null && readError === null,
      inaccessible,
      loading: connected && canView && (!serverInfo || isLoading),
      readError,
      retry: refetchConfig,
    },
  };
}
