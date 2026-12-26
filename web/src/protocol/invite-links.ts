import { encodeConnectionOffer, parseConnectionOfferFromUrl } from "./connection-offer.js";
import {
  isLoopbackHostname,
  normalizeHostname,
  parseHostPort,
  serializeConnectionUriForStorage,
  serializeRelayConnectionUri,
} from "./daemon-endpoints.js";

const OFFER_FRAGMENT = "#offer=";

export interface DirectEndpoint {
  /** `host:port`, with IPv6 hosts bracketed. */
  hostPort: string;
  useTls: boolean;
}

export interface InviteLinks {
  /** Opens the BySpace app already paired, through the relay. */
  app?: string;
  /** Pairs a CLI or SDK client through the relay. */
  relay?: string;
  /** Pairs a client over the daemon's own TCP address, for LAN, Tailscale or another VPN. */
  direct?: string;
}

function encodeOffer(offer: Parameters<typeof encodeConnectionOffer>[0]): string {
  return encodeConnectionOffer(offer);
}

function composeRelayLinks(token: string, pairingUrl: string | null): InviteLinks {
  if (!pairingUrl) {
    return {};
  }
  const offer = parseConnectionOfferFromUrl(pairingUrl);
  if (!offer) {
    return {};
  }
  const invited = { ...offer, invite: token };
  const appBase = pairingUrl.slice(0, pairingUrl.indexOf(OFFER_FRAGMENT));
  return {
    app: `${appBase}${OFFER_FRAGMENT}${encodeOffer(invited)}`,
    relay: serializeRelayConnectionUri({ offer: invited }),
  };
}

const UNSPECIFIED_HOSTS = new Set(["0.0.0.0", "::", "::ffff:0:0"]);

function isUnreachableFromTeammate(url: URL): boolean {
  const host = normalizeHostname(url);
  return UNSPECIFIED_HOSTS.has(host) || isLoopbackHostname(host);
}

function composeDirectLink(token: string, endpoint: DirectEndpoint | null): InviteLinks {
  if (!endpoint) {
    return {};
  }
  try {
    const parts = parseHostPort(endpoint.hostPort);
    const host = parts.isIpv6 ? `[${parts.host}]` : parts.host;
    const dialable = new URL(`ws://${host}:${parts.port}/ws`);
    if (isUnreachableFromTeammate(dialable)) {
      return {};
    }
    return {
      direct: serializeConnectionUriForStorage({
        ...parts,
        useTls: endpoint.useTls,
        invite: token,
      }),
    };
  } catch {
    return {};
  }
}

export function composeInviteLinks(input: {
  token: string;
  relayPairingUrl: string | null;
  directEndpoint: DirectEndpoint | null;
}): InviteLinks {
  return {
    ...composeRelayLinks(input.token, input.relayPairingUrl),
    ...composeDirectLink(input.token, input.directEndpoint),
  };
}
