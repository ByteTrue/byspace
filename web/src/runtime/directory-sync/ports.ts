import type { HostClient, WorkspaceGitClient } from "@/daemon/daemon-connection";
import type { SessionState, WorkspaceDescriptor } from "@/stores/session-store";

export interface DirectoryWorkspaceLabelConnection {
  host: Pick<HostClient, "on">;
  workspaceGit: Pick<
    WorkspaceGitClient,
    | "listWorkspaceLabels"
    | "setWorkspaceLabel"
    | "updateWorkspaceLabel"
    | "deleteWorkspaceLabel"
    | "inspectWorkspaceLabelDelete"
  >;
}

export interface DirectoryOutboxState {
  queuedMessages: SessionState["queuedMessages"];
  failedMessages: SessionState["failedMessages"];
}

export interface DirectorySyncArchivePorts {
  clearAgentPending(serverId: string, agentId: string): void;
  isAgentUndoRestoring(serverId: string, agentId: string): boolean;
  shouldSuppressWorkspace(serverId: string, workspace: WorkspaceDescriptor): boolean;
  isWorkspaceUndoPending(serverId: string, workspaceId: string): boolean;
  confirmWorkspaceUndo(serverId: string, workspaceId: string): void;
  clearWorkspacePending(serverId: string, workspaceId: string): void;
}

export interface DirectorySyncPorts {
  saveOutbox(serverId: string, state: DirectoryOutboxState): void;
  archive: DirectorySyncArchivePorts;
  draft: {
    clearAgentDraft(serverId: string, agentId: string): void;
  };
  workspaceSetup: {
    removeWorkspace(serverId: string, workspaceId: string): void;
  };
  workspaceLabels: {
    connect(serverId: string, connection: DirectoryWorkspaceLabelConnection): Promise<void>;
    disconnect(serverId: string): void;
  };
}

const INERT_ARCHIVE_PORTS: DirectorySyncArchivePorts = {
  clearAgentPending: () => undefined,
  isAgentUndoRestoring: () => false,
  shouldSuppressWorkspace: () => false,
  isWorkspaceUndoPending: () => false,
  confirmWorkspaceUndo: () => undefined,
  clearWorkspacePending: () => undefined,
};

export function createInertDirectorySyncPorts(): DirectorySyncPorts {
  return {
    saveOutbox: () => undefined,
    archive: INERT_ARCHIVE_PORTS,
    draft: { clearAgentDraft: () => undefined },
    workspaceSetup: { removeWorkspace: () => undefined },
    workspaceLabels: {
      connect: async () => undefined,
      disconnect: () => undefined,
    },
  };
}
