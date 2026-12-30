export * from "@byspace/client/node";
import {
  createHostTransportFactory,
  type HostTransportOptions,
  type HostTransportBudget,
  parseHostTarget,
} from "@byspace/client/node";
import { createNodeDeflateRawCodec } from "@getpaseo/protocol/node-frame-codec";
import { DaemonClient, type DaemonClientConfig } from "../daemon-client.js";

// Keep upstream Node callers on the compatibility subclass. The transport
// implementation and the entire RPC connection lifecycle are shared.
export function createHostClient(
  connection: string,
  config: Omit<DaemonClientConfig, "url"> & Pick<HostTransportOptions, "webSocketAgent" | "sshEnv">,
  budget?: HostTransportBudget,
): DaemonClient {
  const target = parseHostTarget(connection);
  const { webSocketAgent, sshEnv, transportFactory, ...clientConfig } = config;
  return new DaemonClient({
    ...clientConfig,
    frameCodecs: clientConfig.frameCodecs ?? [createNodeDeflateRawCodec()],
    url: "ws://host-connector/ws",
    ...(target.password ? { password: target.password } : {}),
    ...(target.kind === "socket" && target.invite && clientConfig.invite === undefined
      ? { invite: target.invite }
      : {}),
    ...(target.kind === "socket" && target.offer
      ? {
          serverId: clientConfig.serverId ?? target.offer.serverId,
          pinnedDaemonPublicKeyB64:
            clientConfig.pinnedDaemonPublicKeyB64 ?? target.offer.daemonPublicKeyB64,
        }
      : {}),
    transportFactory:
      transportFactory ??
      createHostTransportFactory(connection, budget, { webSocketAgent, sshEnv }),
  });
}
