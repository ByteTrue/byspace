import { useEffect, useMemo, useRef } from "react";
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
  inputRef.current = input;
  const { serverId, workspaceId, persistenceKey, isRouteFocused } = input;
  const controller = useMemo(
    () =>
      createWorkspaceBulkCloseController({
        target: { serverId, workspaceId },
        getConnection: () => getHostRuntimeStore().getDaemonConnection(serverId),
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
        closeLayoutOnlyAgent: async (agentId) => {
          const connection = getHostRuntimeStore().getDaemonConnection(serverId);
          if (!connection) {
            throw new Error(i18n.t("common.errors.daemonConnectionUnavailable"));
          }
          const connectionId = await getOrCreateConnectionId();
          await connection.updateAgent(agentId, {
            labels: { [getOpenAgentTabLabel(connectionId)]: "false" },
          });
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
        toast: {
          show: (content, options) => inputRef.current.toast.show(content, options),
          dismiss: (id) => inputRef.current.toast.dismiss(id),
        },
        warn: (message, payload) => {
          console.warn(message, payload);
        },
      }),
    [serverId, workspaceId, persistenceKey],
  );

  useEffect(() => {
    controller.setActive(isRouteFocused);
  }, [controller, isRouteFocused]);

  useEffect(() => () => controller.dispose(), [controller]);

  return { isPending: controller.isPending, closeTabs: controller.closeTabs };
}
