import { describe, expect, it } from "vitest";
import { encodeConnectionOffer } from "@/protocol/connection-offer";
import { relayConnectionFromOffer } from "@/types/host-connection";
import { buildConnectionConfig } from "./test-daemon-connection";
import { parsePairingOfferUrl } from "./pair-offer";

describe("pairing offer parsing", () => {
  it("reads the relay and label from an offer pasted on any static web origin", async () => {
    const offer = {
      v: 2 as const,
      serverId: "srv_static",
      daemonPublicKeyB64: "daemon_key",
      relay: { endpoint: "relay-home.example.com:443", useTls: true },
      label: "Home VPS",
      hostname: "build-box",
    };
    const raw = `https://static.example.org/pair/#offer=${encodeConnectionOffer(offer)}`;
    const parsed = parsePairingOfferUrl(raw);
    expect(parsed.ok).toBe(true);
    if (!parsed.ok) throw new Error("expected parsed offer");
    expect(parsed.offer).toEqual(offer);

    const connection = relayConnectionFromOffer(parsed.offer);
    const config = await buildConnectionConfig(
      connection,
      parsed.offer.serverId,
      { browserContext: { isWeb: true, protocol: "https:" } },
      { getConnectionId: async () => "cid_static", resolveAppVersion: () => "0.37.1" },
    );
    const url = new URL(config.url);
    expect(url.protocol).toBe("wss:");
    expect(url.hostname).toBe("relay-home.example.com");
    expect(url.port).toBe("");
    expect(url.searchParams.get("serverId")).toBe("srv_static");
  });
});
