import { useSyncExternalStore } from "react";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { createMcpServerModel, type McpServerModel, type McpServerState } from "./model";

// A local host can be reachable without Internet. Check its session at dispatch and never
// let the browser's next online event replay work against a different handshake.
export const mcpMutationOptions = { networkMode: "always", retry: false, gcTime: 0 } as const;

const models = new Map<string, McpServerModel>();

/** The one MCP Server model for a host. It observes the host only while subscribed. */
export function mcpServerModelFor(serverId: string): McpServerModel {
  let model = models.get(serverId);
  if (!model) {
    const runtime = getHostRuntimeStore();
    model = createMcpServerModel({
      getConnection: () => {
        const snapshot = runtime.getSnapshot(serverId);
        if (!snapshot || snapshot.helloRejection) return null;
        return {
          client:
            snapshot.connectionStatus === "online"
              ? (snapshot.daemonConnection?.mcp ?? null)
              : null,
          generation: snapshot.connectionGeneration,
          epoch: snapshot.connectionEpoch,
        };
      },
      subscribe: (listener) => runtime.subscribe(serverId, listener),
    });
    models.set(serverId, model);
  }
  return model;
}

export function useMcpServer(model: McpServerModel): McpServerState {
  return useSyncExternalStore(model.subscribe, model.getSnapshot, model.getSnapshot);
}
