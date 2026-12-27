import { describe, expect, it } from "vitest";
import {
  describeActiveConnection,
  describeHostConnection,
  formatConnectionEndpoint,
  isTailscaleEndpoint,
  resolveHostDisplayConnection,
} from "./connection-display";

describe("formatConnectionEndpoint", () => {
  it("strips the default daemon port and standard web ports", () => {
    expect(formatConnectionEndpoint("100.84.12.9:6777")).toBe("100.84.12.9");
    expect(formatConnectionEndpoint("mac-mini.tail123.ts.net:6767")).toBe(
      "mac-mini.tail123.ts.net:6767",
    );
    expect(formatConnectionEndpoint("relay.byspace.sh:443")).toBe("relay.byspace.sh");
  });

  it("keeps custom ports and IPv6 brackets", () => {
    expect(formatConnectionEndpoint("192.168.1.20:7000")).toBe("192.168.1.20:7000");
    expect(formatConnectionEndpoint("[fd7a:115c:a1e0::1]:6777")).toBe("[fd7a:115c:a1e0::1]");
    expect(formatConnectionEndpoint("[fd7a:115c:a1e0::1]:7000")).toBe("[fd7a:115c:a1e0::1]:7000");
  });
});

describe("isTailscaleEndpoint", () => {
  it("matches MagicDNS, Tailscale CGNAT IPv4, and Tailscale IPv6", () => {
    expect(isTailscaleEndpoint("studio.tail99.ts.net:6777")).toBe(true);
    expect(isTailscaleEndpoint("100.64.0.1:6777")).toBe(true);
    expect(isTailscaleEndpoint("100.127.255.254:6777")).toBe(true);
    expect(isTailscaleEndpoint("[fd7a:115c:a1e0::abcd]:6777")).toBe(true);
  });

  it("classifies no-port MagicDNS and Tailscale addresses", () => {
    expect(isTailscaleEndpoint("studio.tail99.ts.net")).toBe(true);
    expect(isTailscaleEndpoint("100.64.0.1")).toBe(true);
    expect(isTailscaleEndpoint("[fd7a:115c:a1e0::abcd]")).toBe(true);
    expect(formatConnectionEndpoint("studio.tail99.ts.net")).toBe("studio.tail99.ts.net");
  });

  it("ignores non-Tailscale 100.x ranges and LAN addresses", () => {
    expect(isTailscaleEndpoint("100.63.255.255:6777")).toBe(false);
    expect(isTailscaleEndpoint("100.128.0.1:6777")).toBe(false);
    expect(isTailscaleEndpoint("192.168.1.44:6777")).toBe(false);
  });
});

describe("describeActiveConnection", () => {
  it("describes local, Tailscale, LAN direct, and relay connections", () => {
    expect(
      describeActiveConnection({
        type: "directTcp",
        endpoint: "localhost:6777",
        display: "localhost:6777",
      }),
    ).toEqual({ kind: "local", detail: null });

    expect(
      describeActiveConnection({
        type: "directTcp",
        endpoint: "mini.tail42.ts.net:6777",
        display: "mini.tail42.ts.net:6777",
      }),
    ).toEqual({ kind: "tailscale", detail: "mini.tail42.ts.net" });

    expect(
      describeActiveConnection({
        type: "directTcp",
        endpoint: "192.168.1.10:6777",
        display: "192.168.1.10:6777",
      }),
    ).toEqual({ kind: "direct", detail: "192.168.1.10" });

    expect(
      describeActiveConnection({
        type: "relay",
        endpoint: "relay.byspace.sh:443",
        display: "relay",
        useTls: true,
      }),
    ).toEqual({ kind: "relay", detail: "relay.byspace.sh" });

    expect(
      describeActiveConnection({
        type: "relay",
        endpoint: "relay.byspace.sh:443",
        display: "relay",
        useTls: true,
        label: "Home VPS",
      }),
    ).toEqual({ kind: "relay", detail: "Home VPS" });
  });
});

describe("resolveHostDisplayConnection", () => {
  it("prefers the pinned route over the first saved route", () => {
    const first = {
      id: "direct:localhost:6777",
      type: "directTcp" as const,
      endpoint: "localhost:6777",
    };
    const pinned = {
      id: "relay:wss:relay.example.com:443",
      type: "relay" as const,
      relayEndpoint: "relay.example.com:443",
      useTls: true,
      daemonPublicKeyB64: "pk",
      label: "Home VPS",
    };
    expect(
      resolveHostDisplayConnection({
        serverId: "srv",
        label: "Host",
        appearance: { color: "none", badgeDisplay: "auto" },
        lifecycle: {},
        connections: [first, pinned],
        pinnedConnectionId: pinned.id,
        createdAt: "2026-01-01T00:00:00.000Z",
        updatedAt: "2026-01-01T00:00:00.000Z",
      }),
    ).toBe(pinned);
    expect(
      resolveHostDisplayConnection({
        serverId: "srv",
        label: "Host",
        appearance: { color: "none", badgeDisplay: "auto" },
        lifecycle: {},
        connections: [first, pinned],
        pinnedConnectionId: null,
        createdAt: "2026-01-01T00:00:00.000Z",
        updatedAt: "2026-01-01T00:00:00.000Z",
      }),
    ).toBe(first);
  });
});

describe("describeHostConnection", () => {
  it("falls back to stored connection metadata when offline", () => {
    expect(
      describeHostConnection({
        id: "direct:100.90.1.2:6777",
        type: "directTcp",
        endpoint: "100.90.1.2:6777",
      }),
    ).toEqual({ kind: "tailscale", detail: "100.90.1.2" });

    expect(
      describeHostConnection({
        id: "relay:relay.byspace.sh:443",
        type: "relay",
        relayEndpoint: "relay.byspace.sh:443",
        daemonPublicKeyB64: "pk",
      }),
    ).toEqual({ kind: "relay", detail: "relay.byspace.sh" });
    expect(
      describeHostConnection({
        id: "relay:relay.byspace.sh:443",
        type: "relay",
        relayEndpoint: "relay.byspace.sh:443",
        daemonPublicKeyB64: "pk",
        label: "Home VPS",
      }),
    ).toEqual({ kind: "relay", detail: "Home VPS" });
  });

  it("classifies no-port MagicDNS and accepts bare loopback hosts", () => {
    expect(
      describeHostConnection({
        id: "direct:studio.tail99.ts.net",
        type: "directTcp",
        endpoint: "studio.tail99.ts.net",
      }),
    ).toEqual({ kind: "tailscale", detail: "studio.tail99.ts.net" });
    expect(
      describeHostConnection({
        id: "direct:localhost",
        type: "directTcp",
        endpoint: "localhost",
      }),
    ).toEqual({ kind: "local", detail: null });
  });

  it("uses the origin host label for routed connections", () => {
    const connection = {
      id: "routed:srv_origin",
      type: "routed" as const,
      originServerId: "srv_origin",
    };
    expect(describeHostConnection(connection, { originLabel: "Build Box" })).toEqual({
      kind: "routed",
      detail: "Build Box",
    });
    expect(
      describeActiveConnection(
        { type: "routed", endpoint: "srv_origin", display: "routed" },
        { originLabel: "Build Box" },
      ),
    ).toEqual({ kind: "routed", detail: "Build Box" });
    expect(describeHostConnection(connection)).toEqual({
      kind: "routed",
      detail: "srv_origin",
    });
  });
});
