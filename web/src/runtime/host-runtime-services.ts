import type { DaemonConnection, HostClient, McpClient } from "@/daemon/daemon-connection";
import { createMemoryDeviceKeyStore, type DeviceKeyStore } from "@/daemon/device-auth";
import type { HostProfile } from "@/types/host-connection";
import {
  createInertDirectorySyncPorts,
  type DirectorySyncPorts,
} from "@/runtime/directory-sync/ports";

export type QueuedAgentMessageSendResult =
  | { status: "missing" }
  | { status: "submitted" }
  | { status: "unconfirmed" }
  | { status: "failed"; errorMessage: string };

export interface HostRuntimeProjectIconsPort {
  setHosts(serverIds: Iterable<string>): void;
  restore(): Promise<void>;
  reconcileServerId(oldServerId: string, newServerId: string): void;
}

export interface HostRuntimeQueuedMessagesPort {
  isBlocked(serverId: string, agentId: string): boolean;
  sendNow(input: {
    serverId: string;
    agentId: string;
    connection: DaemonConnection;
    messageId: string;
  }): Promise<QueuedAgentMessageSendResult>;
}

export interface HostRuntimeServices {
  getDeviceKeyStore(): DeviceKeyStore;
  confirmHostKeyChange(host: HostProfile): Promise<boolean>;
  mountServerPushRouter(input: { connection: DaemonConnection; serverId: string }): () => void;
  revokePushNotifications(input: {
    connection: DaemonConnection | null;
    serverId: string;
  }): Promise<void>;
  clearOutbox(serverId: string): void;
  forgetRunningChildTools(serverId: string): void;
  clearWorkspaceSetup(serverId: string): void;
  invalidateAfterReconnect(serverId: string): void;
  projectIcons: HostRuntimeProjectIconsPort;
  queuedMessages: HostRuntimeQueuedMessagesPort;
  directorySync: DirectorySyncPorts;
}

export interface HostRuntimePushConnection extends Pick<
  DaemonConnection,
  "isConnected" | "registerPushToken" | "unregisterPushToken"
> {
  host: Pick<HostClient, "subscribeConnectionStatus">;
  mcp: Pick<McpClient, "getLastServerInfoMessage">;
}

export function createInertHostRuntimeServices(): HostRuntimeServices {
  return {
    getDeviceKeyStore: () => createMemoryDeviceKeyStore(),
    confirmHostKeyChange: async () => false,
    mountServerPushRouter: () => () => undefined,
    revokePushNotifications: async () => undefined,
    clearOutbox: () => undefined,
    forgetRunningChildTools: () => undefined,
    clearWorkspaceSetup: () => undefined,
    invalidateAfterReconnect: () => undefined,
    projectIcons: {
      setHosts: () => undefined,
      restore: async () => undefined,
      reconcileServerId: () => undefined,
    },
    queuedMessages: {
      isBlocked: () => false,
      sendNow: async () => ({ status: "missing" }),
    },
    directorySync: createInertDirectorySyncPorts(),
  };
}
