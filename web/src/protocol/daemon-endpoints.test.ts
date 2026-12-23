import { describe, expect, test } from "vitest";

import {
  buildDaemonWebSocketUrl,
  buildRelayWebSocketUrl,
  CURRENT_RELAY_PROTOCOL_VERSION,
  extractHostPortFromWebSocketUrl,
  normalizeRelayEndpointHostPort,
  parseConnectionUri,
  parseRelayConnectionUri,
  serializeConnectionUri,
  serializeRelayConnectionUri,
  serializeConnectionUriForStorage,
} from "./daemon-endpoints.js";

describe("connection URI parsing", () => {
  test("round-trips a tcp host and port", () => {
    const parsed = parseConnectionUri("tcp://localhost:6767");

    expect(parsed).toEqual({
      host: "localhost",
      port: 6767,
      isIpv6: false,
      useTls: false,
    });
    expect(serializeConnectionUri(parsed)).toBe("tcp://localhost:6767");
  });

  test("round-trips an SSL-enabled tcp host and port", () => {
    const parsed = parseConnectionUri("tcp://example.com:443?ssl=true");

    expect(parsed).toEqual({
      host: "example.com",
      port: 443,
      isIpv6: false,
      useTls: true,
    });
    expect(serializeConnectionUri(parsed)).toBe("tcp://example.com:443?ssl=true");
  });

  test("round-trips an IPv6 host", () => {
    const parsed = parseConnectionUri("tcp://[::1]:6767?ssl=true");

    expect(parsed).toEqual({
      host: "::1",
      port: 6767,
      isIpv6: true,
      useTls: true,
    });
    expect(serializeConnectionUri(parsed)).toBe("tcp://[::1]:6767?ssl=true");
  });

  test("rejects a missing port", () => {
    expect(() => parseConnectionUri("tcp://localhost")).toThrow("Connection URI port is required");
  });

  test("rejects an invalid scheme", () => {
    expect(() => parseConnectionUri("http://localhost:6767")).toThrow(
      "Connection URI protocol must be tcp:",
    );
  });

  test("parses password without including it in the public serializer", () => {
    const parsed = parseConnectionUri("tcp://localhost:6767?ssl=true&password=secret");

    expect(parsed).toEqual({
      host: "localhost",
      port: 6767,
      isIpv6: false,
      useTls: true,
      password: "secret",
    });
    expect(serializeConnectionUri(parsed)).toBe("tcp://localhost:6767?ssl=true");
    expect(serializeConnectionUriForStorage(parsed)).toBe(
      "tcp://localhost:6767?ssl=true&password=secret",
    );
  });

  test("rejects userinfo passwords", () => {
    expect(() => parseConnectionUri("tcp://:secret@localhost:6767?ssl=true")).toThrow(
      "Connection URI userinfo is not supported",
    );
  });
});

describe("daemon websocket URLs", () => {
  test("uses ws for port 443 when TLS is disabled", () => {
    expect(buildDaemonWebSocketUrl("example.com:443", { useTls: false })).toBe(
      "ws://example.com:443/ws",
    );
  });

  test("uses wss for non-443 ports when TLS is enabled", () => {
    expect(buildDaemonWebSocketUrl("example.com:6767", { useTls: true })).toBe(
      "wss://example.com:6767/ws",
    );
  });
});

describe("relay websocket URL versioning", () => {
  test("sets the v2 protocol version", () => {
    const url = new URL(
      buildRelayWebSocketUrl({
        endpoint: "relay.byspace.cc.cd:443",
        useTls: true,
        serverId: "srv_test",
        role: "client",
      }),
    );

    expect(CURRENT_RELAY_PROTOCOL_VERSION).toBe("2");
    expect(url.searchParams.get("v")).toBe("2");
    expect(url.searchParams.has("connectionId")).toBe(false);
  });

  test("includes connectionId when provided (server data sockets)", () => {
    const url = new URL(
      buildRelayWebSocketUrl({
        endpoint: "relay.byspace.cc.cd:443",
        useTls: true,
        serverId: "srv_test",
        role: "server",
        connectionId: "conn_abc123",
      }),
    );

    expect(url.searchParams.get("connectionId")).toBe("conn_abc123");
  });
});

describe("relay websocket URLs", () => {
  test("uses ws for port 443 when TLS is disabled", () => {
    const url = new URL(
      buildRelayWebSocketUrl({
        endpoint: "relay.byspace.cc.cd:443",
        useTls: false,
        serverId: "srv_test",
        role: "client",
      }),
    );

    expect(url.protocol).toBe("ws:");
  });

  test("uses wss for non-443 ports when TLS is enabled", () => {
    const url = new URL(
      buildRelayWebSocketUrl({
        endpoint: "relay.byspace.cc.cd:6767",
        useTls: true,
        serverId: "srv_test",
        role: "client",
      }),
    );

    expect(url.protocol).toBe("wss:");
  });

  test("round-trips IPv6 relay endpoints with TLS enabled", () => {
    const wsUrl = buildRelayWebSocketUrl({
      endpoint: "[::1]:443",
      useTls: true,
      serverId: "srv_test",
      role: "client",
    });
    const url = new URL(wsUrl);

    expect(url.protocol).toBe("wss:");
    expect(extractHostPortFromWebSocketUrl(wsUrl)).toBe("[::1]:443");
  });
});

describe("normalizeRelayEndpointHostPort", () => {
  test("lowercases the host so equivalent spellings share one endpoint", () => {
    expect(normalizeRelayEndpointHostPort("Relay.Example.com", true)).toBe("relay.example.com:443");
  });

  test("fills the TLS default port for a bare host", () => {
    expect(normalizeRelayEndpointHostPort("app-beta.byspace.cc.cd", true)).toBe(
      "app-beta.byspace.cc.cd:443",
    );
  });

  test("fills the plain default port when TLS is off", () => {
    expect(normalizeRelayEndpointHostPort("relay.example.com", false)).toBe("relay.example.com:80");
  });

  test("assumes TLS when the flag is absent", () => {
    expect(normalizeRelayEndpointHostPort("relay.example.com")).toBe("relay.example.com:443");
  });

  test("leaves an endpoint that already carries a port alone", () => {
    expect(normalizeRelayEndpointHostPort("127.0.0.1:6778", true)).toBe("127.0.0.1:6778");
  });

  test("brackets a bare IPv6 host", () => {
    expect(normalizeRelayEndpointHostPort("[::1]", true)).toBe("[::1]:443");
  });

  test("rejects an empty endpoint", () => {
    expect(() => normalizeRelayEndpointHostPort("  ", true)).toThrow("Host is required");
  });
});

describe("relay connection URI v3 route and security", () => {
  const routeId = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq";

  test("round-trips a relay endpoint label through relay://", () => {
    const offer = {
      v: 2 as const,
      serverId: "srv_host",
      daemonPublicKeyB64: "pk_test",
      relay: { endpoint: "relay.example.com:443", useTls: true },
      label: "Home VPS",
    };
    const uri = serializeRelayConnectionUri({ offer });
    expect(parseRelayConnectionUri(uri).offer).toEqual(offer);
  });

  test("round-trips route and protected security through relay://", () => {
    const uri = `relay://relay.example.com:443/srv_host?key=pk_test&route=${routeId}&ssl=true&security=protected`;
    const parsed = parseRelayConnectionUri(uri);
    expect(parsed.offer).toEqual({
      v: 3,
      serverId: "srv_host",
      daemonPublicKeyB64: "pk_test",
      relay: { endpoint: "relay.example.com:443", useTls: true, routeId },
      minimumSecurityMode: "protected",
    });
    expect(serializeRelayConnectionUri({ offer: parsed.offer })).toBe(uri);
  });

  test("serializes v3 offers omitting TLS with the port-443 default", () => {
    const uri = serializeRelayConnectionUri({
      offer: {
        v: 3,
        serverId: "srv_host",
        daemonPublicKeyB64: "pk_test",
        relay: { endpoint: "relay.example.com:443", routeId },
      },
    });
    const parsedUrl = new URL(uri);
    expect(parsedUrl.searchParams.get("ssl")).toBe("true");
    expect(parseRelayConnectionUri(uri).offer.relay.useTls).toBe(true);
  });

  test.each([
    "relay://relay.example.com:443/srv_test?key=k&security=legacy",
    "relay://relay.example.com:443/srv_test?key=k&security=protected&security=protected",
    "relay://relay.example.com:443/srv_test?key=k&route=" + routeId + "&route=" + routeId,
    "relay://relay.example.com:443/srv_test?key=k&route=srv_other",
    "relay://relay.example.com:443/srv_test?key=k&route=rt-bad",
  ])("rejects invalid route/security parameters in %s", (badUri) => {
    expect(() => parseRelayConnectionUri(badUri)).toThrow();
  });
});
