import { parseRelayAddress, type RelayEndpoint } from "@getpaseo/protocol/relay-endpoints";

export function getHostedRelay(): RelayEndpoint | null {
  const hosted = parseRelayAddress(process.env.EXPO_PUBLIC_BYSPACE_RELAY_ENDPOINT?.trim() ?? "");
  return hosted.ok && hosted.impliedUseTls !== false
    ? { endpoint: hosted.endpoint, useTls: true }
    : null;
}
