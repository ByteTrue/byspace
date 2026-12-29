import { useSyncExternalStore } from "react";
import type { HostClient, McpClient } from "@/daemon/daemon-connection";
import { i18n } from "@/i18n/i18next";
import type { SessionOutboundMessage } from "@/protocol/messages";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import {
  createMcpServerModel,
  type McpServerClient,
  type McpServerObservation,
  type McpServerModel,
  type McpServerState,
} from "./model";

// A local host can be reachable without Internet. Check its session at dispatch and never
// let the browser's next online event replay work against a different handshake.
export const mcpMutationOptions = { networkMode: "always", retry: false, gcTime: 0 } as const;

// The convenience observers drop subscription IDs. Keep the IDs returned by the same
// domain RPCs so reconnect can distinguish an old broadcast on a reused connection.
function observation<T extends { subscriptionId?: string }>(
  request: (options: { observe: boolean }) => Promise<T>,
  listen: (update: (message: SessionOutboundMessage) => void) => () => void,
): McpServerObservation<T> {
  return {
    subscribe(observer) {
      const off = listen(observer.update);
      void request({ observe: true })
        .then((snapshot) => {
          if (!snapshot.subscriptionId) throw new Error(i18n.t("common.errors.unexpected"));
          return observer.snapshot(snapshot, snapshot.subscriptionId);
        })
        .catch(observer.error);
      return off;
    },
    async release() {
      await request({ observe: false });
    },
  };
}

interface McpDomains {
  mcp: McpClient;
  host: HostClient;
}

function observedClient({ mcp, host }: McpDomains): McpServerClient {
  return {
    ...mcp,
    observeMcpServerStatus: () =>
      observation(mcp.getMcpServerStatus, (update) => host.on("mcp_server.status.changed", update)),
    observeMcpServerAccess: () =>
      observation(mcp.getMcpServerAccess, (update) => host.on("mcp_server.access.changed", update)),
  };
}

const models = new Map<string, McpServerModel>();

/** The one MCP Server model for a host. It observes the host only while subscribed. */
export function mcpServerModelFor(serverId: string): McpServerModel {
  let model = models.get(serverId);
  if (!model) {
    const runtime = getHostRuntimeStore();
    let bound: McpDomains | null = null;
    let client: McpServerClient | null = null;
    let offStatus: (() => void) | null = null;
    model = createMcpServerModel({
      getConnection() {
        const snapshot = runtime.getSnapshot(serverId);
        if (!snapshot || snapshot.helloRejection) return null;
        return {
          client,
          generation: snapshot.connectionGeneration,
          epoch: snapshot.connectionEpoch,
        };
      },
      subscribe(listener) {
        function bind() {
          const snapshot = runtime.getSnapshot(serverId);
          const next =
            snapshot?.connectionStatus === "online" && !snapshot.helloRejection
              ? snapshot.daemonConnection
              : null;
          if (bound === next) return;
          offStatus?.();
          bound = next;
          client = next ? observedClient(next) : null;
          // A scope change arrives as server info without a connection transition.
          offStatus = next ? next.host.on("status", listener) : null;
        }
        bind();
        const offRuntime = runtime.subscribe(serverId, () => {
          bind();
          listener();
        });
        return () => {
          offRuntime();
          offStatus?.();
          offStatus = null;
          client = null;
          bound = null;
        };
      },
    });
    models.set(serverId, model);
  }
  return model;
}

export function useMcpServer(model: McpServerModel): McpServerState {
  return useSyncExternalStore(model.subscribe, model.getSnapshot, model.getSnapshot);
}
