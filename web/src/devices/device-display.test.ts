import { describe, expect, it } from "vitest";
import type { TFunction } from "i18next";
import type { DaemonSessionSummary } from "@/protocol/messages";
import {
  describeSessionStatus,
  formatAppDetail,
  formatAuthMethodLabel,
  formatDeviceDetail,
  formatSessionHint,
  formatSessionTitle,
} from "./device-display";

const translations: Record<string, string> = {
  "devices.connected.thisDevice": "This device",
  "devices.transport.local": "Local",
  "devices.transport.tailscale": "Tailscale",
  "devices.transport.relay": "Relay",
  "devices.transport.hub": "Hub",
  "devices.transport.direct": "Direct",
  "devices.transport.viaHost": "Via host",
  "devices.kind.desktop": "Desktop",
  "devices.kind.mobile": "Mobile",
  "devices.kind.web": "Web",
  "devices.kind.hub": "Hub",
  "devices.kind.plugin": "Plugin",
  "devices.kind.host": "Host",
  "devices.auth.localMachine": "Local machine",
  "devices.auth.password": "Password",
  "devices.auth.openAccess": "Open access",
  "devices.auth.deviceKey": "Device key",
  "devices.auth.agent": "Agent",
  "devices.status.reconnecting": "Reconnecting",
};

const t = ((key: string, options?: { host?: string }) => {
  if (key === "devices.transport.via" && options?.host) {
    return `Via ${options.host}`;
  }
  return translations[key] ?? key;
}) as unknown as TFunction;

function makeSession(overrides: Partial<DaemonSessionSummary> = {}): DaemonSessionSummary {
  return {
    sessionId: "sess_1",
    principalId: "owner",
    isCurrentSession: false,
    name: null,
    platform: null,
    clientType: "browser",
    appVersion: "0.37.1",
    transport: "local",
    permissions: ["daemon.read", "workspace.read"],
    connectedAt: "2026-12-01T10:00:00.000Z",
    socketCount: 1,
    ...overrides,
  };
}

describe("device-display formatting", () => {
  it("formats desktop, mobile, and web details with OS and observed IP", () => {
    const desktop = makeSession({
      isCurrentSession: true,
      name: "MacBook Pro",
      appKind: "desktop",
      platform: "macos",
      osName: "macOS",
      osVersion: "15.3.1",
      transport: "local",
      remoteIp: "127.0.0.1",
      ipSource: "direct",
      authMethod: "local_credential",
    });
    expect(formatSessionTitle(desktop, t)).toBe("MacBook Pro");
    expect(formatSessionHint(desktop, null, t)).toBe("This device · Local · macOS 15.3");
    expect(formatDeviceDetail(desktop)).toBe("MacBook Pro · macOS 15.3.1");
    expect(formatAppDetail(desktop, t)).toBe("Desktop 0.37.1");
    expect(formatAuthMethodLabel(desktop.authMethod, t)).toBe("Local machine");

    const android = makeSession({
      name: "Pixel 9 Pro",
      clientType: "mobile",
      appKind: "mobile",
      platform: "android",
      osName: "Android",
      osVersion: "15",
      deviceModel: "Pixel 9 Pro",
      transport: "tailscale",
      remoteIp: "100.84.12.9",
      ipSource: "direct",
      authMethod: "password",
    });
    expect(formatSessionTitle(android, t)).toBe("Pixel 9 Pro");
    expect(formatSessionHint(android, null, t)).toBe("Tailscale · 100.84.12.9 · Android 15");
    expect(formatDeviceDetail(android)).toBe("Pixel 9 Pro · Android 15");
    expect(formatAppDetail(android, t)).toBe("Mobile 0.37.1");

    const web = makeSession({
      isCurrentSession: true,
      name: "Chrome on macOS",
      clientType: "browser",
      appKind: "web",
      platform: "web",
      browserName: "Chrome",
      osName: "macOS",
      transport: "relay",
      remoteIp: null,
      ipSource: null,
    });
    expect(formatSessionTitle(web, t)).toBe("Chrome on macOS");
    expect(formatSessionHint(web, null, t)).toBe("This device · Relay");
    expect(formatDeviceDetail(web)).toBe("Chrome · macOS");
    expect(formatAppDetail(web, t)).toBe("Web 0.37.1");
  });

  it("shows Linux in the collapsed hint and the distro in the expanded device detail", () => {
    const linux = makeSession({
      name: "workstation",
      appKind: "desktop",
      platform: "linux",
      osName: "Linux",
      osVersion: "Ubuntu 24.04.1 LTS",
      transport: "direct",
      remoteIp: "192.168.1.42",
      ipSource: "direct",
    });
    expect(formatSessionHint(linux, null, t)).toBe("Direct · 192.168.1.42 · Linux");
    expect(formatDeviceDetail(linux)).toBe("workstation · Ubuntu 24.04.1 LTS");
  });

  it("falls back cleanly for unnamed legacy clients and Hub", () => {
    const legacy = makeSession({
      isCurrentSession: true,
      name: null,
      clientType: "mobile",
      platform: null,
      appVersion: "0.18.2",
      transport: "relay",
    });
    expect(formatSessionTitle(legacy, t)).toBe("This device");
    expect(formatSessionHint(legacy, null, t)).toBe("Relay · Mobile 0.18.2");
    expect(formatDeviceDetail(legacy)).toBeNull();

    const hub = makeSession({
      name: "BySpace Hub",
      clientType: "hub",
      appKind: "hub",
      appVersion: null,
      transport: "hub",
    });
    expect(formatSessionTitle(hub, t)).toBe("BySpace Hub");
    expect(formatSessionHint(hub, null, t)).toBe("Hub");
    expect(formatDeviceDetail(hub)).toBeNull();
    expect(formatAppDetail(hub, t)).toBe("Hub");
  });

  it("maps daemon auth methods", () => {
    expect(formatAuthMethodLabel("local_credential", t)).toBe("Local machine");
    expect(formatAuthMethodLabel("password", t)).toBe("Password");
    expect(formatAuthMethodLabel("header_bearer", t)).toBe("Password");
    expect(formatAuthMethodLabel("unprotected", t)).toBe("Open access");
    expect(formatAuthMethodLabel("device_key", t)).toBe("Device key");
    expect(formatAuthMethodLabel("agent_credential", t)).toBe("Agent");
    expect(formatAuthMethodLabel(null, t)).toBeNull();
  });
});

describe("describeSessionStatus", () => {
  it("marks a session with no sockets as reconnecting", () => {
    expect(describeSessionStatus(makeSession({ socketCount: 0 }), t)).toEqual({
      isReconnecting: true,
      tone: "warning",
      label: "Reconnecting",
    });
    expect(describeSessionStatus(makeSession({ socketCount: 2 }), t)).toEqual({
      isReconnecting: false,
      tone: "online",
      label: undefined,
    });
  });
});
