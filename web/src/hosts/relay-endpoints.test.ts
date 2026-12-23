import { describe, expect, test } from "vitest";
import {
  createOfficialRelayEndpoint,
  enableOfficialRelayEndpoint,
  isOfficialRelayEndpoint,
  normalizeRelayEndpointAddress,
  OFFICIAL_RELAY_ENDPOINT_ID,
  relayEndpointAddressKey,
} from "./relay-endpoints";
import type { RelayEndpoint } from "@/protocol/messages";

describe("relay endpoint address normalization", () => {
  test.each([
    ["relay.example.com", true, "relay.example.com:443", true],
    ["relay.example.com", false, "relay.example.com:80", false],
    ["Relay.Example.com:8080", false, "relay.example.com:8080", false],
    ["wss://Relay.Example.com/ws", false, "relay.example.com:443", true],
    ["ws://relay.example.com", true, "relay.example.com:80", false],
    ["https://relay.example.com", false, "relay.example.com:443", true],
    ["http://relay.example.com:9000", false, "relay.example.com:9000", false],
    ["[::1]", true, "[::1]:443", true],
    ["ws://[::1]:9000", false, "[::1]:9000", false],
  ])("%s (%s) -> %s", (input, useTls, expected, expectedTls) => {
    expect(normalizeRelayEndpointAddress(input, useTls)).toEqual({
      address: expected,
      useTls: expectedTls,
    });
  });

  test.each([
    "",
    "   ",
    "ws://",
    "ftp://relay.example.com",
    "http://user:pass@relay.example.com",
    "relay.example.com:0",
    "relay.example.com:70000",
    "relay.example.com:abc",
    "::1",
    "wss://relay.example.com?token=x",
  ])("rejects invalid address %j", (input) => {
    expect(() => normalizeRelayEndpointAddress(input, true)).toThrow();
  });
});

describe("official relay endpoint", () => {
  test("is disabled by default and can be enabled or added back", () => {
    expect(createOfficialRelayEndpoint({ enabled: false, existingEndpoints: [] })).toMatchObject({
      id: OFFICIAL_RELAY_ENDPOINT_ID,
      address: "app.byspace.cc.cd:443",
      useTls: true,
      enabled: false,
    });

    const custom: RelayEndpoint = {
      id: "relay_vps",
      label: "VPS",
      address: "relay.example.com:443",
      useTls: true,
      internalAddress: null,
      internalUseTls: null,
      enabled: false,
    };
    const added = enableOfficialRelayEndpoint([custom]);
    expect(added).toHaveLength(2);
    expect(added[1]).toMatchObject({ id: OFFICIAL_RELAY_ENDPOINT_ID, enabled: true });
    expect(added[0].enabled).toBe(false);

    const hosted: RelayEndpoint = {
      ...createOfficialRelayEndpoint({ enabled: false, existingEndpoints: [] }),
      label: "Hosted",
    };
    const enabled = enableOfficialRelayEndpoint([hosted]);
    expect(enabled).toHaveLength(1);
    expect(enabled[0]).toMatchObject({ id: OFFICIAL_RELAY_ENDPOINT_ID, enabled: true });
  });

  test("never rewrites a customized entry that holds the official id", () => {
    const customized: RelayEndpoint = {
      id: OFFICIAL_RELAY_ENDPOINT_ID,
      label: "My self-hosted relay",
      address: "relay.example.com:443",
      useTls: false,
      internalAddress: null,
      internalUseTls: null,
      enabled: false,
    };
    expect(isOfficialRelayEndpoint(customized)).toBe(false);
    const enabled = enableOfficialRelayEndpoint([customized]);
    expect(enabled).toHaveLength(2);
    expect(enabled[0]).toEqual(customized);
    expect(enabled[1]).toMatchObject({
      label: "Official relay",
      address: "app.byspace.cc.cd:443",
      useTls: true,
      enabled: true,
    });
    expect(enabled[1].id).not.toBe(OFFICIAL_RELAY_ENDPOINT_ID);
  });

  test("enables a matching official-address entry without rewriting its label or TLS", () => {
    const edited: RelayEndpoint = {
      id: "relay_my_official",
      label: "Edited hosted",
      address: "app.byspace.cc.cd:443",
      useTls: false,
      internalAddress: null,
      internalUseTls: null,
      enabled: false,
    };
    const enabled = enableOfficialRelayEndpoint([edited]);
    expect(enabled).toEqual([{ ...edited, enabled: true }]);
  });
});

describe("relay endpoint address key", () => {
  test("normalizes address spelling and keeps TLS settings distinct", () => {
    expect(relayEndpointAddressKey({ address: "WSS://Relay.Example.com/ws", useTls: false })).toBe(
      relayEndpointAddressKey({ address: "relay.example.com", useTls: true }),
    );
    expect(relayEndpointAddressKey({ address: "relay.example.com:443", useTls: true })).not.toBe(
      relayEndpointAddressKey({ address: "relay.example.com:443", useTls: false }),
    );
  });
});
