import { useProviderSubagentStore } from "@/subagents/provider-store";
import { encodeImages } from "@/attachments/encode-images";
import { clearOutbox, saveOutbox } from "@/composer/outbox";
import { dispatchComposerAgentMessage, sendQueuedComposerMessageNow } from "@/composer/actions";
import { providerSwitchBlocksQueue } from "@/composer/provider-switch/store";
import { createMessageSubmissionWriter } from "@/composer/submission/writer";
import { trackOutboxSend } from "@/composer/track-outbox-send";
import {
  clearWorkspaceArchivePending,
  confirmWorkspaceArchiveUndo,
  isWorkspaceArchiveUndoPending,
  isWorkspaceArchiveUndoRestoringAgent,
  shouldSuppressWorkspaceForLocalArchive,
} from "@/contexts/session-workspace-upserts";
import { queryClient } from "@/data/query-client";
import {
  invalidateServerDataQueriesAfterReconnect,
  mountServerDataPushRouter,
} from "@/data/push-router";
import { getAppDeviceKeyStore } from "@/devices/device-key-store";
import { invalidateCheckoutGitQueriesForServer } from "@/git/query-keys";
import { clearArchiveAgentPending } from "@/hooks/use-archive-agent";
import { projectIconCache } from "@/projects/icon-cache";
import { revokePushNotifications } from "@/push-notifications";
import { schedulesQueryBaseKey } from "@/schedules/aggregated-schedules";
import { buildDraftStoreKey } from "@/stores/draft-keys";
import { useDraftStore } from "@/stores/draft-store";
import { useSessionStore } from "@/stores/session-store";
import { useWorkspaceSetupStore } from "@/stores/workspace-setup-store";
import { confirmDialog } from "@/utils/confirm-dialog";
import { workspaceLabels } from "@/workspace-labels";
import type { DirectorySyncPorts } from "@/runtime/directory-sync/ports";
import type { HostRuntimeServices } from "@/runtime/host-runtime-services";

export function createAppDirectorySyncPorts(): DirectorySyncPorts {
  return {
    saveOutbox: (serverId, state) => {
      saveOutbox(serverId, {
        queuedMessages: state.queuedMessages,
        failedMessages: state.failedMessages,
      });
    },
    archive: {
      clearAgentPending: (serverId, agentId) =>
        clearArchiveAgentPending({ queryClient, serverId, agentId }),
      isAgentUndoRestoring: (serverId, agentId) =>
        isWorkspaceArchiveUndoRestoringAgent({ serverId, agentId }),
      shouldSuppressWorkspace: (serverId, workspace) =>
        shouldSuppressWorkspaceForLocalArchive({ serverId, workspace }),
      isWorkspaceUndoPending: (serverId, workspaceId) =>
        isWorkspaceArchiveUndoPending({ serverId, workspaceId }),
      confirmWorkspaceUndo: (serverId, workspaceId) =>
        confirmWorkspaceArchiveUndo({ serverId, workspaceId }),
      clearWorkspacePending: (serverId, workspaceId) =>
        clearWorkspaceArchivePending({ serverId, workspaceId }),
    },
    draft: {
      clearAgentDraft: (serverId, agentId) => {
        useDraftStore.getState().clearDraftInput({
          draftKey: buildDraftStoreKey({ serverId, agentId }),
        });
      },
    },
    workspaceSetup: {
      removeWorkspace: (serverId, workspaceId) => {
        useWorkspaceSetupStore.getState().removeWorkspace({ serverId, workspaceId });
      },
    },
    workspaceLabels: {
      connect: (serverId, connection) => workspaceLabels.connect({ serverId, connection }),
      disconnect: (serverId) => workspaceLabels.disconnect(serverId),
    },
  };
}

export function createAppHostRuntimeServices(): HostRuntimeServices {
  return {
    getDeviceKeyStore: () => getAppDeviceKeyStore(),
    confirmHostKeyChange: (host) =>
      confirmDialog({
        title: "Host key changed",
        message: `${host.label} presents a different public key than the one saved on this device. Its address or relay data may have been tampered with. Connect only if you expected this host to be reinstalled.`,
        confirmLabel: "Connect anyway",
        destructive: true,
      }),
    mountServerPushRouter: ({ connection, serverId }) =>
      mountServerDataPushRouter({ connection, queryClient, serverId }),
    revokePushNotifications: async ({ connection, serverId }) => {
      await revokePushNotifications({ connection, serverId });
    },
    clearOutbox: (serverId) => clearOutbox(serverId),
    forgetRunningChildTools: (serverId) =>
      useProviderSubagentStore.getState().forgetRunningTools(serverId),
    clearWorkspaceSetup: (serverId) => {
      useWorkspaceSetupStore.getState().clearServer(serverId);
    },
    invalidateAfterReconnect: (serverId) => {
      void invalidateCheckoutGitQueriesForServer(queryClient, serverId);
      invalidateServerDataQueriesAfterReconnect({ queryClient, serverId });
      void queryClient.invalidateQueries({ queryKey: schedulesQueryBaseKey });
    },
    projectIcons: {
      setHosts: (serverIds) => projectIconCache.setHosts(serverIds),
      restore: () => projectIconCache.restore(),
      reconcileServerId: (oldServerId, newServerId) =>
        projectIconCache.reconcileServerId(oldServerId, newServerId),
    },
    queuedMessages: {
      isBlocked: (serverId, agentId) => providerSwitchBlocksQueue(serverId, agentId),
      sendNow: ({ serverId, agentId, connection, messageId }) =>
        sendQueuedComposerMessageNow({
          agentId,
          messageId,
          queue: {
            read: (queuedAgentId) =>
              useSessionStore.getState().sessions[serverId]?.queuedMessages.get(queuedAgentId) ??
              [],
            write: (update) => useSessionStore.getState().setQueuedMessages(serverId, update),
          },
          submitMessage: async ({ text, attachments, providerSwitch }) => {
            await trackOutboxSend(
              serverId,
              agentId,
              text,
              attachments,
              messageId,
              () =>
                dispatchComposerAgentMessage({
                  messageId,
                  providerSwitch,
                  connection,
                  agentId,
                  text,
                  attachments,
                  encodeImages,
                  submission: createMessageSubmissionWriter(serverId),
                }),
              providerSwitch,
            );
          },
        }),
    },
    directorySync: createAppDirectorySyncPorts(),
  };
}
