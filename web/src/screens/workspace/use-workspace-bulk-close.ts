import { useLayoutEffect, useMemo, useRef } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { applyArchivedAgentCloseResults } from "@/hooks/use-archive-agent";
import { i18n } from "@/i18n/i18next";
import { getOpenAgentTabLabel } from "@/protocol/agent-labels";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { resolveCloseAgentTabPolicy } from "@/subagents";
import { useSessionStore } from "@/stores/session-store";
import { useWorkspaceLayoutStore } from "@/stores/workspace-layout-store";
import { getOrCreateConnectionId } from "@/utils/connection-id";
import type { ToastApi } from "@/widgets/toast-host";
import {
  bulkCloseArchiveFailureToastId,
  showBulkCloseFailureToast,
} from "@/screens/workspace/workspace-bulk-close-failure-toast";
import type { CloseWorkspaceTabWithCleanupInput } from "@/screens/workspace/workspace-bulk-close";
import {
  createWorkspaceBulkCloseController,
  type WorkspaceBulkCloseController,
} from "@/screens/workspace/workspace-bulk-close-controller";

export interface UseWorkspaceBulkCloseInput {
  serverId: string;
  workspaceId: string;
  persistenceKey: string | null;
  isRouteFocused: boolean;
  isTabClosing: (tabId: string) => boolean;
  closeTab: (tabId: string, action: () => Promise<void>) => Promise<void>;
  closeWorkspaceTabWithCleanup: (input: CloseWorkspaceTabWithCleanupInput) => void;
  archiveAgent: (input: { serverId: string; agentId: string }) => Promise<void>;
  queryClient: QueryClient;
  toast: ToastApi;
  onClosedTabIds: (tabIds: ReadonlySet<string>) => void;
}

export function useWorkspaceBulkClose(
  input: UseWorkspaceBulkCloseInput,
): Pick<WorkspaceBulkCloseController, "isPending" | "closeTabs"> {
  const inputRef = useRef(input);
  useLayoutEffect(() => {
    inputRef.current = input;
  });
  const { serverId, workspaceId, persistenceKey, isRouteFocused } = input;
  const controller = useMemo(
    () =>
      createWorkspaceBulkCloseController({
        getConnection: () => {
          const connection = getHostRuntimeStore().getDaemonConnection(serverId);
          return connection?.isConnected ? connection : null;
        },
        getConnectionEpoch: () => getHostRuntimeStore().getSnapshot(serverId)?.connectionEpoch ?? 0,
        isTabClosing: (tabId) => inputRef.current.isTabClosing(tabId),
        getWorkspaceTabs: () =>
          persistenceKey ? useWorkspaceLayoutStore.getState().getWorkspaceTabs(persistenceKey) : [],
        resolveRetryPolicy: (agentId) => {
          const agent = useSessionStore.getState().sessions[serverId]?.agents?.get(agentId) ?? null;
          if (!agent || agent.archivedAt) {
            return "unavailable";
          }
          const policy = resolveCloseAgentTabPolicy(agent);
          if (policy.kind === "archive-on-close") {
            return "archive";
          }
          if (policy.kind === "layout-only") {
            return "layout-only";
          }
          return "non-closable";
        },
        closeTab: (tabId, action) => inputRef.current.closeTab(tabId, action),
        closeWorkspaceTabWithCleanup: (cleanupInput) => {
          if (!inputRef.current.persistenceKey) {
            return;
          }
          inputRef.current.closeWorkspaceTabWithCleanup(cleanupInput);
        },
        closeLayoutOnlyAgent: async (agentId, isCurrent) => {
          const connection = getHostRuntimeStore().getDaemonConnection(serverId);
          if (!connection?.isConnected) {
            throw new Error(i18n.t("common.errors.daemonConnectionUnavailable"));
          }
          const connectionId = await getOrCreateConnectionId();
          if (!isCurrent()) return;
          await connection.updateAgent(agentId, {
            labels: { [getOpenAgentTabLabel(connectionId)]: "false" },
          });
          if (!isCurrent()) return;
          const latestAgent =
            useSessionStore.getState().sessions[serverId]?.agents?.get(agentId) ?? null;
          if (latestAgent && resolveCloseAgentTabPolicy(latestAgent).kind === "archive-on-close") {
            await inputRef.current.archiveAgent({ serverId, agentId });
          }
        },
        applyArchivedAgents: (results) => {
          applyArchivedAgentCloseResults({
            queryClient: inputRef.current.queryClient,
            serverId,
            results,
          });
        },
        onClosedTabIds: (tabIds) => inputRef.current.onClosedTabIds(tabIds),
        showFailure: (notice) => {
          showBulkCloseFailureToast({
            ...notice,
            target: { serverId, workspaceId },
            toast: inputRef.current.toast,
          });
        },
        dismissFailure: () => {
          inputRef.current.toast.dismiss(bulkCloseArchiveFailureToastId({ serverId, workspaceId }));
        },
        warn: (message, payload) => {
          console.warn(message, payload);
        },
      }),
    [serverId, workspaceId, persistenceKey],
  );

  useLayoutEffect(() => {
    controller.setActive(isRouteFocused);
    return () => controller.setActive(false);
  }, [controller, isRouteFocused]);

  return controller;
}
