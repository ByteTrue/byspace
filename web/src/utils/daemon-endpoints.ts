import {
  buildDaemonWebSocketUrl,
  buildRelayWebSocketUrl as buildSharedRelayWebSocketUrl,
  deriveLabelFromEndpoint,
  extractHostPortFromWebSocketUrl,
  normalizeHostPort,
  normalizeRelayEndpointHostPort,
  parseConnectionUri,
  parseRelayConnectionUri,
  serializeRelayConnectionUri,
  parseHostPort,
  serializeConnectionUri,
  serializeConnectionUriForStorage,
  type HostPortParts,
} from "@/protocol/daemon-endpoints";

export { decodeOfferFragmentPayload } from "@/protocol/connection-offer";

export type { HostPortParts };

export {
  buildDaemonWebSocketUrl,
  deriveLabelFromEndpoint,
  extractHostPortFromWebSocketUrl,
  normalizeHostPort,
  normalizeRelayEndpointHostPort,
  parseConnectionUri,
  parseRelayConnectionUri,
  serializeRelayConnectionUri,
  parseHostPort,
  serializeConnectionUri,
  serializeConnectionUriForStorage,
};

export function buildRelayWebSocketUrl(params: {
  endpoint: string;
  serverId: string;
  routeId?: string;
  useTls: boolean;
}): string {
  return buildSharedRelayWebSocketUrl({ ...params, role: "client" });
}
