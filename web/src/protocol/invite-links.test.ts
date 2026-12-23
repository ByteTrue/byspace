import { describe, expect, test } from "vitest";
import { composeInviteLinks } from "./invite-links";
import { encodeConnectionOffer, parseConnectionOfferFromUrl } from "./connection-offer";
import { parseDirectConnectionInput } from "@/hosts/direct-connection";
import {
  parseConnectionUri,
  parseRelayConnectionUri,
  serializeConnectionUri,
  serializeConnectionUriForStorage,
  serializeRelayConnectionUri,
} from "./daemon-endpoints";

function pairingUrlWithOffer() {
  const offer = {
    v: 2 as const,
    serverId: "srv_relay",
    daemonPublicKeyB64: "daemon_key",
    relay: { endpoint: "relay.example:443", useTls: true },
    hostname: "host",
  };
  return `https://app.example/#offer=${encodeConnectionOffer(offer)}`;
}

describe("composeInviteLinks", () => {
  test("carries the invite on every relay link and keeps the app origin", () => {
    const pairingUrl = pairingUrlWithOffer();
    const links = composeInviteLinks({
      token: "tok",
      relayPairingUrl: pairingUrl,
      directEndpoint: null,
    });
    expect(links.app?.startsWith("https://app.example/#offer=")).toBe(true);
    const parsed = parseConnectionOfferFromUrl(links.app!);
    expect(parsed?.invite).toBe("tok");
    expect(parsed?.serverId).toBe("srv_relay");
    expect(links.relay).toContain("relay://relay.example:443/srv_relay");
    expect(links.relay).toContain("invite=tok");
    expect(links.direct).toBeUndefined();
    const relayUri = parseRelayConnectionUri(links.relay!);
    expect(relayUri.offer.invite).toBe("tok");
    expect(serializeRelayConnectionUri({ offer: relayUri.offer })).toContain("invite=tok");
  });

  test("keeps the relay endpoint label on the app and CLI invite links", () => {
    const offer = {
      v: 2 as const,
      serverId: "srv_relay",
      daemonPublicKeyB64: "daemon_key",
      relay: { endpoint: "relay.example:443", useTls: true },
      label: "Home VPS",
    };
    const links = composeInviteLinks({
      token: "tok",
      relayPairingUrl: `https://app.example/#offer=${encodeConnectionOffer(offer)}`,
      directEndpoint: null,
    });
    expect(parseConnectionOfferFromUrl(links.app!)?.label).toBe("Home VPS");
    expect(parseRelayConnectionUri(links.relay!).offer.label).toBe("Home VPS");
  });

  test("omits loopback and unspecified direct addresses", () => {
    for (const hostPort of [
      "127.0.0.1:6777",
      "localhost:6777",
      "[::1]:6777",
      "0.0.0.0:6777",
      "[::]:6777",
    ]) {
      const links = composeInviteLinks({
        token: "tok",
        relayPairingUrl: null,
        directEndpoint: { hostPort, useTls: false },
      });
      expect(links).toEqual({});
    }
  });

  test("composes a dialable direct link with ssl and invite parameters", () => {
    const lan = composeInviteLinks({
      token: "tok",
      relayPairingUrl: null,
      directEndpoint: { hostPort: "100.64.0.7:6777", useTls: false },
    });
    expect(lan.direct).toBe("tcp://100.64.0.7:6777?invite=tok");
    expect(parseConnectionUri(lan.direct!)).toMatchObject({
      host: "100.64.0.7",
      port: 6777,
      invite: "tok",
    });

    const tls = composeInviteLinks({
      token: "tok",
      relayPairingUrl: null,
      directEndpoint: { hostPort: "daemon.example.org:443", useTls: true },
    });
    expect(tls.direct).toBe("tcp://daemon.example.org:443?ssl=true&invite=tok");
    expect(parseConnectionUri(tls.direct!)).toMatchObject({ useTls: true, invite: "tok" });

    const ipv6 = composeInviteLinks({
      token: "tok",
      relayPairingUrl: null,
      directEndpoint: { hostPort: "[fd00::7]:6777", useTls: false },
    });
    expect(ipv6.direct).toBe("tcp://[fd00::7]:6777?invite=tok");
  });

  test("round-trips invite on storage URIs while public serialization stays clean", () => {
    const parsed = parseConnectionUri("tcp://localhost:6767?ssl=true&invite=inv_tok_123");
    expect(parsed).toMatchObject({ invite: "inv_tok_123", useTls: true });
    expect(serializeConnectionUriForStorage(parsed)).toBe(
      "tcp://localhost:6767?ssl=true&invite=inv_tok_123",
    );
    expect(serializeConnectionUri(parsed)).toBe("tcp://localhost:6767?ssl=true");
    expect(() => parseConnectionUri("tcp://localhost:6767?invite=a&invite=b")).toThrow();
  });
});

describe("direct connection invite capture", () => {
  test("captures invite tokens from tcp and relay URIs for host setup", () => {
    expect(parseDirectConnectionInput("tcp://100.64.0.12:6777?invite=inv_tok_123")).toEqual({
      kind: "tcp",
      endpoint: "100.64.0.12:6777",
      useTls: false,
      invite: "inv_tok_123",
    });
    const relay = parseDirectConnectionInput(
      "relay://relay.example:443/srv_1?key=daemon_key&invite=inv_relay_123",
    );
    expect(relay).toMatchObject({
      kind: "relay",
      serverId: "srv_1",
      daemonPublicKeyB64: "daemon_key",
      invite: "inv_relay_123",
    });
  });
});
