import { useCallback, useMemo } from "react";
import {
  WorkspaceRecoveryActionChangedError,
  WorkspaceRecoveryConflictError,
} from "@/daemon/daemon-connection";
import { useMutation } from "@tanstack/react-query";
import { useFetchQuery } from "@/data/query";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { toErrorMessage } from "@/lib/error-messages";
import {
  recoverWorkspaceSelection,
  resolveWorkspaceRecoveryModel,
  type WorkspaceRecoveryController,
  type SupportedWorkspaceRecoveryAction,
} from "./model";

export type { WorkspaceRecoveryController, WorkspaceRecoveryModel } from "./model";

const MIN_RECOVERY_LOADING_MS = 350;

function waitForAnimationFrame(): Promise<void> {
  return new Promise((resolve) => requestAnimationFrame(() => resolve()));
}

async function waitForRecoveryLoadingPresentation(): Promise<void> {
  // The first callback runs before paint. Waiting for the following frame gives
  // React a paint opportunity before a fast daemon response adds the workspace.
  await waitForAnimationFrame();
  await waitForAnimationFrame();
}

function waitForMinimumRecoveryLoadingTime(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, MIN_RECOVERY_LOADING_MS));
}

export function useWorkspaceRecovery(input: {
  serverId: string;
  workspaceId: string;
  agentId?: string | null;
  enabled: boolean;
}): WorkspaceRecoveryController {
  const connection = useHostRuntimeConnection(input.serverId);
  const isConnected = useHostRuntimeIsConnected(input.serverId);
  const serverInfo = useSessionStore((store) => store.sessions[input.serverId]?.serverInfo ?? null);

  const inspection = useFetchQuery({
    queryKey: ["workspaceRecovery", input.serverId, input.workspaceId],
    dataShape: "value",
    staleTimeMs: 5_000,
    enabled: Boolean(input.enabled && connection && isConnected),
    queryFn: async () => {
      if (!connection) {
        throw new Error("The host connection is unavailable.");
      }
      return connection.workspaceGit.inspectWorkspaceRecovery(input.workspaceId);
    },
    retry: false,
  });

  const restoreMutation = useMutation({
    mutationFn: async (expectedAction: SupportedWorkspaceRecoveryAction) => {
      if (!connection || !isConnected) {
        throw new Error("The host disconnected before the workspace could be recovered.");
      }
      await waitForRecoveryLoadingPresentation();
      await waitForMinimumRecoveryLoadingTime();
      await recoverWorkspaceSelection({
        expectedAction,
        connection,
        workspaceId: input.workspaceId,
        agentId: input.agentId,
      });
    },
    onError: async (error) => {
      if (error instanceof WorkspaceRecoveryActionChangedError) await inspection.refetch();
    },
  });

  const state = useMemo(
    () =>
      resolveWorkspaceRecoveryModel({
        enabled: input.enabled,
        connected: isConnected,
        hasConnection: connection !== null,
        hasServerInfo: serverInfo !== null,
        inspection: {
          pending: inspection.isPending,
          error: inspection.isError ? toErrorMessage(inspection.error) : null,
          data: inspection.data,
        },
        restore: {
          pending: restoreMutation.isPending,
          attemptedAction: restoreMutation.variables,
          error: restoreMutation.isError ? toErrorMessage(restoreMutation.error) : null,
          conflictingWorkspaceId:
            restoreMutation.error instanceof WorkspaceRecoveryConflictError
              ? restoreMutation.error.conflictingWorkspaceId
              : null,
        },
      }),
    [
      connection,
      input.enabled,
      inspection.data,
      inspection.error,
      inspection.isError,
      inspection.isPending,
      isConnected,
      restoreMutation.error,
      restoreMutation.isError,
      restoreMutation.variables,
      restoreMutation.isPending,
      serverInfo,
    ],
  );

  const restore = useCallback(() => {
    if (state.kind === "recoverable") restoreMutation.mutate(state.recovery.action);
  }, [restoreMutation, state]);
  const retryInspection = useCallback(() => {
    void inspection.refetch();
  }, [inspection]);

  return { state, restore, retryInspection };
}
