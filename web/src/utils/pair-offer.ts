import { parseRelayConnectionUri } from "@/protocol/daemon-endpoints";
import { connectToDaemon } from "@/utils/test-daemon-connection";
import { relayConnectionFromOffer, type HostProfile } from "@/types/host-connection";
import {
  ConnectionOfferSchema,
  decodeOfferFragmentPayload,
  type ConnectionOffer,
} from "@/protocol/connection-offer";

export type PairOfferErrorKey = "required" | "missingOffer" | "emptyOffer" | "invalid";

export type ParsedPairingOffer =
  | { ok: true; offer: ConnectionOffer }
  | { ok: false; errorKey: PairOfferErrorKey };

/**
 * Parses a pairing link (.../#offer=...) into a validated connection offer.
 * Error keys map onto pairing.link.errors.* i18n keys at the call site.
 */
export function parsePairingOfferUrl(raw: string): ParsedPairingOffer {
  if (!raw) {
    return { ok: false, errorKey: "required" };
  }
  const trimmed = raw.trim();
  if (trimmed.startsWith("relay://") || trimmed.includes("#connect=")) {
    try {
      return { ok: true, offer: parseRelayConnectionUri(trimmed).offer };
    } catch {
      return { ok: false, errorKey: "invalid" };
    }
  }
  if (!raw.includes("#offer=")) {
    return { ok: false, errorKey: "missingOffer" };
  }
  const idx = raw.indexOf("#offer=");
  const encoded = raw.slice(idx + "#offer=".length).trim();
  if (!encoded) {
    return { ok: false, errorKey: "emptyOffer" };
  }
  try {
    const payload = decodeOfferFragmentPayload(encoded);
    return { ok: true, offer: ConnectionOfferSchema.parse(payload) };
  } catch {
    return { ok: false, errorKey: "invalid" };
  }
}

/**
 * Probes the daemon behind a pairing link and persists the connection.
 * Shared by the paste-pairing-link modal and the setup guide modal.
 */
export async function pairWithOfferUrl(args: {
  rawUrl: string;
  offer: ConnectionOffer;
  knownServerIds: readonly string[];
  existingHosts?: readonly HostProfile[];
  upsert: (url: string, hostname?: string, password?: string) => Promise<HostProfile>;
  // The daemon password. A relay connection must prove it, so pairing without one only works
  // against a host that has none set — which is exactly what this probe finds out.
  daemonPassword?: string;
}): Promise<{ profile: HostProfile; hostname: string | null; isNewHost: boolean }> {
  let effectivePassword = args.daemonPassword;
  if (!effectivePassword && !args.offer.invite && args.existingHosts) {
    // The device saves one daemon credential per Host, shared by direct and relay routes. Reusing
    // it when adding the first relay route lets that route prove the daemon password without
    // asking again.
    const saved = args.existingHosts.find((host) => host.serverId === args.offer.serverId);
    effectivePassword = saved?.password;
  }
  const trimmedUrl = args.rawUrl.trim();
  if (
    !effectivePassword &&
    !args.offer.invite &&
    (trimmedUrl.startsWith("relay://") || trimmedUrl.includes("#connect="))
  ) {
    try {
      effectivePassword = parseRelayConnectionUri(trimmedUrl).password ?? undefined;
    } catch {
      // ignore
    }
  }
  const baseConnection = relayConnectionFromOffer(args.offer);
  const savedHost = args.existingHosts?.find((host) => host.serverId === args.offer.serverId);
  const pinnedProtected =
    savedHost?.connections.some(
      (connection) =>
        connection.type === "relay" &&
        connection.daemonPublicKeyB64 === baseConnection.daemonPublicKeyB64 &&
        connection.minimumSecurityMode === "protected",
    ) ?? false;
  const connection =
    pinnedProtected && baseConnection.minimumSecurityMode !== "protected"
      ? { ...baseConnection, minimumSecurityMode: "protected" as const }
      : baseConnection;
  const { connection: probeConnection, hostname } = await connectToDaemon(connection, {
    serverId: args.offer.serverId,
    ...(effectivePassword ? { password: effectivePassword } : {}),
    ...(args.offer.invite ? { invite: args.offer.invite } : {}),
  });
  await probeConnection.close().catch(() => undefined);

  const isNewHost = !args.knownServerIds.includes(args.offer.serverId);
  const profile = await args.upsert(args.rawUrl, hostname ?? undefined, effectivePassword);
  return { profile, hostname, isNewHost };
}
