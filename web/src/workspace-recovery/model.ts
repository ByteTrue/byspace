import type { WorkspaceRestoreInput } from "@/daemon/daemon-connection";
import type { WorkspaceRecoveryState as AuthoritativeWorkspaceRecoveryState } from "@/protocol/messages";

type AuthoritativeRecoverableWorkspace = Extract<
  AuthoritativeWorkspaceRecoveryState,
  { kind: "recoverable" }
>;

export type SupportedWorkspaceRecoveryAction = WorkspaceRestoreInput["expectedAction"];

type SupportedRecoverableWorkspace = Omit<AuthoritativeRecoverableWorkspace, "action"> & {
  action: SupportedWorkspaceRecoveryAction;
};

export type WorkspaceRecoveryModel =
  | { kind: "idle" }
  | { kind: "checking" }
  | {
      kind: "recoverable";
      recovery: SupportedRecoverableWorkspace;
      phase: "ready" | "restoring" | "failed";
      error: string | null;
    }
  | { kind: "unsupportedAction"; action: string }
  | {
      kind: "unavailable";
      recovery: Extract<AuthoritativeWorkspaceRecoveryState, { kind: "unavailable" }>;
    }
  | { kind: "inspectionFailed"; error: string };

export interface WorkspaceRecoveryController {
  state: WorkspaceRecoveryModel;
  restore: () => void;
  retryInspection: () => void;
}

export interface WorkspaceSelectionRecoveryConnection {
  workspaceGit: {
    restoreWorkspace: (input: WorkspaceRestoreInput) => Promise<unknown>;
  };
  agent: {
    refreshAgent: (agentId: string) => Promise<unknown>;
  };
}

export async function recoverWorkspaceSelection(input: {
  connection: WorkspaceSelectionRecoveryConnection;
  workspaceId: string;
  expectedAction: SupportedWorkspaceRecoveryAction;
  agentId?: string | null;
}): Promise<void> {
  await input.connection.workspaceGit.restoreWorkspace({
    workspaceId: input.workspaceId,
    expectedAction: input.expectedAction,
  });
  if (input.agentId) {
    await input.connection.agent.refreshAgent(input.agentId);
  }
}

function resolveRecoveryPhase(input: {
  pending: boolean;
  error: string | null;
}): "ready" | "restoring" | "failed" {
  if (input.pending) {
    return "restoring";
  }
  if (input.error) {
    return "failed";
  }
  return "ready";
}

function getSupportedRecovery(
  recovery: AuthoritativeWorkspaceRecoveryState | undefined,
): SupportedRecoverableWorkspace | null {
  if (recovery?.kind !== "recoverable") {
    return null;
  }
  if (recovery.action !== "restore" && recovery.action !== "unarchive") {
    return null;
  }
  return { ...recovery, action: recovery.action };
}

export function resolveWorkspaceRecoveryModel(input: {
  enabled: boolean;
  connected: boolean;
  hasConnection: boolean;
  hasServerInfo: boolean;
  inspection: {
    pending: boolean;
    error: string | null;
    data: AuthoritativeWorkspaceRecoveryState | undefined;
  };
  restore: {
    pending: boolean;
    error: string | null;
    attemptedAction?: SupportedWorkspaceRecoveryAction;
    conflictingWorkspaceId?: string | null;
  };
}): WorkspaceRecoveryModel {
  const supportedRecovery = getSupportedRecovery(input.inspection.data);
  if (input.restore.pending && supportedRecovery) {
    return {
      kind: "recoverable",
      recovery: supportedRecovery,
      phase: "restoring",
      error: null,
    };
  }
  if (!input.enabled || !input.connected || !input.hasConnection) {
    return { kind: "idle" };
  }
  if (!input.hasServerInfo) {
    return { kind: "checking" };
  }
  if (input.inspection.pending) {
    return { kind: "checking" };
  }
  if (input.inspection.error) {
    return { kind: "inspectionFailed", error: input.inspection.error };
  }
  if (input.inspection.data?.kind === "unavailable") {
    return { kind: "unavailable", recovery: input.inspection.data };
  }
  if (input.restore.conflictingWorkspaceId && supportedRecovery) {
    return {
      kind: "unavailable",
      recovery: {
        kind: "unavailable",
        workspaceId: supportedRecovery.workspaceId,
        reason: "workspace_conflict",
        message: input.restore.error ?? "An active workspace already exists.",
        conflictingWorkspaceId: input.restore.conflictingWorkspaceId,
      },
    };
  }
  if (input.inspection.data?.kind === "recoverable" && !supportedRecovery) {
    return { kind: "unsupportedAction", action: input.inspection.data.action };
  }
  if (supportedRecovery) {
    return {
      kind: "recoverable",
      recovery: supportedRecovery,
      phase:
        input.restore.attemptedAction && input.restore.attemptedAction !== supportedRecovery.action
          ? "ready"
          : resolveRecoveryPhase(input.restore),
      error: input.restore.error,
    };
  }
  return { kind: "checking" };
}
