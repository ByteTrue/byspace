import { describe, expect, it } from "vitest";
import { z } from "zod";

import {
  ConnectionOfferSchema,
  decodeOfferFragmentPayload,
  encodeConnectionOffer,
  parseConnectionOfferFromUrl,
} from "./connection-offer.js";

function encodeBase64UrlNoPadUtf8(input: string): string {
  return Buffer.from(input, "utf8")
    .toString("base64")
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/g, "");
}

describe("connection offer", () => {
  it("decodes base64url JSON payloads", () => {
    const payload = {
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.byspace.cc.cd:443" },
    };

    expect(decodeOfferFragmentPayload(encodeBase64UrlNoPadUtf8(JSON.stringify(payload)))).toEqual(
      payload,
    );
  });

  it("parses connection offers from QR-style URLs", () => {
    const offer = ConnectionOfferSchema.parse({
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.byspace.cc.cd:443" },
    });
    const encoded = encodeBase64UrlNoPadUtf8(JSON.stringify(offer));

    expect(parseConnectionOfferFromUrl(`https://app.byspace.cc.cd/#offer=${encoded}`)).toEqual(
      offer,
    );
  });

  it("parses a labelled offer pasted on any static web origin", () => {
    const payload = {
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.example.com:443", useTls: true },
      label: "Home VPS",
    };
    const encoded = encodeBase64UrlNoPadUtf8(JSON.stringify(payload));

    expect(
      parseConnectionOfferFromUrl(`https://static.example.org/app/?view=pair#offer=${encoded}`),
    ).toEqual(payload);
  });

  it("round-trips the optional hostname in V2 offers", () => {
    const payload = {
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.byspace.cc.cd:443" },
      hostname: "mbp.local",
    };
    const encoded = encodeBase64UrlNoPadUtf8(JSON.stringify(payload));

    expect(parseConnectionOfferFromUrl(`https://app.byspace.cc.cd/#offer=${encoded}`)).toEqual(
      payload,
    );
  });

  it("accepts old V2 payloads without hostname", () => {
    const payload = {
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.byspace.cc.cd:443" },
    };
    const encoded = encodeBase64UrlNoPadUtf8(JSON.stringify(payload));

    expect(parseConnectionOfferFromUrl(`https://app.byspace.cc.cd/#offer=${encoded}`)).toEqual(
      payload,
    );
  });

  it("allows a legacy-shaped client to ignore the new hostname field", () => {
    const legacySchema = z.object({
      v: z.literal(2),
      serverId: z.string().min(1),
      daemonPublicKeyB64: z.string().min(1),
      relay: z.object({
        endpoint: z.string().min(1),
        useTls: z.boolean().optional(),
      }),
    });
    const payload = {
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.byspace.cc.cd:443" },
      hostname: "mbp.local",
    };

    expect(legacySchema.parse(payload)).toEqual({
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.byspace.cc.cd:443" },
    });
  });

  it("leaves relay TLS unset when absent", () => {
    expect(
      ConnectionOfferSchema.parse({
        v: 2,
        serverId: "server-123",
        daemonPublicKeyB64: "pubkey",
        relay: { endpoint: "relay.example.com:80" },
      }),
    ).toEqual({
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.example.com:80" },
    });
  });

  it("round-trips relay TLS in offers without rejecting extra relay fields", () => {
    const offer = ConnectionOfferSchema.parse({
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.example.com:443", useTls: true, extra: "future" },
    });
    const encoded = encodeBase64UrlNoPadUtf8(JSON.stringify(offer));

    expect(parseConnectionOfferFromUrl(`https://app.byspace.cc.cd/#offer=${encoded}`)).toEqual({
      v: 2,
      serverId: "server-123",
      daemonPublicKeyB64: "pubkey",
      relay: { endpoint: "relay.example.com:443", useTls: true },
    });
  });

  it("returns null when the URL has no offer fragment", () => {
    expect(parseConnectionOfferFromUrl("https://app.byspace.cc.cd/pair")).toBeNull();
  });
});

describe("connection offer v3 and security mode", () => {
  const routeId = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq";

  it("round-trips v3 offers with routeId and minimumSecurityMode", () => {
    const offer = {
      v: 3 as const,
      serverId: "srv_v3",
      daemonPublicKeyB64: "pk_test",
      relay: { endpoint: "relay.byspace.cc.cd:443", useTls: true, routeId },
      minimumSecurityMode: "protected" as const,
    };
    const encoded = encodeConnectionOffer(offer);
    expect(parseConnectionOfferFromUrl(`https://app.byspace.cc.cd/#offer=${encoded}`)).toEqual(
      offer,
    );
  });

  it.each(["", "srv_not_a_route", "rt-bad", `rt-${"A".repeat(52)}`, `rt-${"a".repeat(51)}`])(
    "rejects invalid v3 routeId %j",
    (badRouteId) => {
      const invalid = {
        v: 3,
        serverId: "srv_v3",
        daemonPublicKeyB64: "pk_test",
        relay: { endpoint: "relay.byspace.cc.cd:443", routeId: badRouteId },
      };
      expect(() => ConnectionOfferSchema.parse(invalid)).toThrow();
    },
  );

  it("rejects unknown security modes", () => {
    expect(() =>
      ConnectionOfferSchema.parse({
        v: 2,
        serverId: "srv_v2",
        daemonPublicKeyB64: "pk_test",
        relay: { endpoint: "relay.byspace.cc.cd:443" },
        minimumSecurityMode: "legacy",
      }),
    ).toThrow();
  });
});
