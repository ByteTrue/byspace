import { z } from "zod";

/**
 * Rotatable self-proving relay route id carried by v3 pairing offers.
 */
export const RELAY_ROUTE_ID_PATTERN = /^rt-[a-z2-7]{52}$/;

const RelayEndpointSchema = z.object({
  endpoint: z.string().min(1),
  useTls: z.boolean().optional(),
});

/**
 * Relay-only pairing offer (v2).
 *
 * `serverId` is a stable daemon identifier scoped to `BYSPACE_HOME`, and is also
 * used as the relay session identifier.
 */
export const ConnectionOfferV2Schema = z.object({
  v: z.literal(2),
  serverId: z.string().min(1),
  daemonPublicKeyB64: z.string().min(1),
  relay: RelayEndpointSchema,
  minimumSecurityMode: z.literal("protected").optional(),
  hostname: z.string().min(1).optional(),
  label: z.string().min(1).optional(),
  invite: z.string().min(1).optional(),
});

export type ConnectionOfferV2 = z.infer<typeof ConnectionOfferV2Schema>;

/**
 * Relay-only pairing offer (v3) carrying a rotatable `rt-*` route.
 */
export const ConnectionOfferV3Schema = z.object({
  v: z.literal(3),
  serverId: z.string().min(1),
  daemonPublicKeyB64: z.string().min(1),
  relay: RelayEndpointSchema.extend({
    routeId: z.string().regex(RELAY_ROUTE_ID_PATTERN),
  }),
  minimumSecurityMode: z.literal("protected").optional(),
  hostname: z.string().min(1).optional(),
  label: z.string().min(1).optional(),
  invite: z.string().min(1).optional(),
});

export type ConnectionOfferV3 = z.infer<typeof ConnectionOfferV3Schema>;

export const ConnectionOfferSchema = z.discriminatedUnion("v", [
  ConnectionOfferV2Schema,
  ConnectionOfferV3Schema,
]);
export type ConnectionOffer = ConnectionOfferV2 | ConnectionOfferV3;

function decodeBase64UrlToUtf8(input: string): string {
  const base64 = input.replace(/-/g, "+").replace(/_/g, "/");
  const padded = base64.padEnd(base64.length + ((4 - (base64.length % 4)) % 4), "=");
  const binary = globalThis.atob(padded);
  const bytes = Uint8Array.from(binary, (char) => char.charCodeAt(0));
  return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
}

export function encodeConnectionOffer(offer: ConnectionOffer): string {
  const bytes = new TextEncoder().encode(JSON.stringify(offer));
  let binary = "";
  for (const byte of bytes) {
    binary += String.fromCharCode(byte);
  }
  return globalThis.btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function decodeOfferFragmentPayload(encoded: string): unknown {
  const json = decodeBase64UrlToUtf8(encoded);
  return JSON.parse(json) as unknown;
}

const OFFER_FRAGMENT_PREFIX = "#offer=";

function extractOfferFragmentEncoded(input: string): string | null {
  const trimmed = input.trim();
  if (!trimmed) return null;
  const fragmentIndex = trimmed.indexOf(OFFER_FRAGMENT_PREFIX);
  if (fragmentIndex === -1) return null;
  const encoded = trimmed.slice(fragmentIndex + OFFER_FRAGMENT_PREFIX.length).trim();
  return encoded.length > 0 ? encoded : null;
}

/**
 * Parse a pairing-offer URL of the form `https://app.byspace.cc.cd/#offer=<base64url>`.
 *
 * Returns `null` if the input has no `#offer=` fragment. Throws if the fragment
 * exists but the payload is malformed or fails schema validation.
 */
export function parseConnectionOfferFromUrl(input: string): ConnectionOffer | null {
  const encoded = extractOfferFragmentEncoded(input);
  if (!encoded) return null;
  const payload = decodeOfferFragmentPayload(encoded);
  return ConnectionOfferSchema.parse(payload);
}
