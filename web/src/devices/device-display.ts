import type { Translate } from "@/i18n/translate";
import { DAEMON_PERMISSIONS, type DaemonPermission } from "@/protocol/daemon-permissions";
import { type DaemonSessionSummary } from "@/protocol/messages";

export function formatTransportLabel(
  transport: DaemonSessionSummary["transport"],
  viaHostName: string | null,
  t: Translate,
): string {
  switch (transport) {
    case "local_ipc":
    case "local":
      return t("devices.transport.local");
    case "tailscale":
      return t("devices.transport.tailscale");
    case "relay":
      return t("devices.transport.relay");
    case "hub":
      return t("devices.transport.hub");
    case "via":
      return viaHostName
        ? t("devices.transport.via", { host: viaHostName })
        : t("devices.transport.viaHost");
    case "direct":
      return t("devices.transport.direct");
  }
}

export function formatAppKindLabel(
  session: Pick<DaemonSessionSummary, "appKind" | "clientType" | "platform">,
  t: Translate,
): string {
  switch (session.appKind) {
    case "desktop":
      return t("devices.kind.desktop");
    case "mobile":
      return t("devices.kind.mobile");
    case "web":
      return t("devices.kind.web");
    case "hub":
      return t("devices.kind.hub");
    case "cli":
      return "CLI";
    case "mcp":
      return "MCP";
    case "plugin":
      return t("devices.kind.plugin");
    case "daemon":
      return t("devices.kind.host");
    default:
      break;
  }
  if (
    session.platform === "macos" ||
    session.platform === "linux" ||
    session.platform === "windows"
  ) {
    return t("devices.kind.desktop");
  }
  if (session.platform === "ios" || session.platform === "android") {
    return t("devices.kind.mobile");
  }
  if (session.clientType === "browser" || session.platform === "web") {
    return t("devices.kind.web");
  }
  if (session.clientType === "mobile") return t("devices.kind.mobile");
  if (session.clientType === "hub") return t("devices.kind.hub");
  if (session.clientType === "cli") return "CLI";
  return "MCP";
}

function osNameFromPlatform(platform: string | null | undefined): string | null {
  switch (platform) {
    case "macos":
      return "macOS";
    case "linux":
      return "Linux";
    case "windows":
      return "Windows";
    case "ios":
      return "iOS";
    case "android":
      return "Android";
    default:
      return null;
  }
}

function shortenNumericVersion(version: string): string {
  const match = version.match(/^(\d+(?:\.\d+)?)/);
  return match?.[1] ?? version;
}

export function formatOsLabel(
  session: Pick<DaemonSessionSummary, "osName" | "osVersion" | "platform">,
  options: { compact: boolean },
): string | null {
  const osName = session.osName ?? osNameFromPlatform(session.platform);
  const osVersion = session.osVersion ?? null;
  if (!osName) return osVersion;

  if (options.compact) {
    if (
      osVersion &&
      (osName === "macOS" || osName === "iOS" || osName === "iPadOS" || osName === "Android") &&
      /^\d/.test(osVersion)
    ) {
      return `${osName} ${shortenNumericVersion(osVersion)}`;
    }
    return osName;
  }

  if (!osVersion) return osName;
  if (osName === "Linux" && !/^\d/.test(osVersion)) {
    return osVersion;
  }
  return `${osName} ${osVersion}`;
}

export function formatSessionTitle(session: DaemonSessionSummary, t: Translate): string {
  if (session.name?.trim()) return session.name.trim();
  if (session.isCurrentSession) return t("devices.connected.thisDevice");
  return formatAppKindLabel(session, t);
}

export function formatSessionHint(
  session: DaemonSessionSummary,
  viaHostName: string | null,
  t: Translate,
): string {
  const title = formatSessionTitle(session, t);
  const thisDeviceLabel = t("devices.connected.thisDevice");
  const parts: string[] = [];
  if (session.isCurrentSession && title !== thisDeviceLabel) {
    parts.push(thisDeviceLabel);
  }
  parts.push(formatTransportLabel(session.transport, viaHostName, t));
  if (
    session.remoteIp &&
    (session.transport === "tailscale" ||
      session.transport === "direct" ||
      session.transport === "relay")
  ) {
    parts.push(session.remoteIp);
  }
  const shortOs = formatOsLabel(session, { compact: true });
  if (shortOs && !title.toLowerCase().includes(shortOs.toLowerCase())) {
    parts.push(shortOs);
  } else if (
    !shortOs &&
    !session.name?.trim() &&
    session.appVersion &&
    session.transport !== "hub" &&
    session.clientType !== "hub"
  ) {
    const kind = formatAppKindLabel(session, t);
    const fallbackDetail = `${kind} ${session.appVersion}`;
    if (fallbackDetail !== title) {
      parts.push(fallbackDetail);
    }
  }
  return parts.join(" · ");
}

export function formatDeviceDetail(session: DaemonSessionSummary): string | null {
  const osDetail = formatOsLabel(session, { compact: false });
  const primary =
    session.deviceModel ??
    session.browserName ??
    (session.appKind === "desktop" ? session.name : null);

  if (primary && osDetail) {
    if (primary.toLowerCase() === osDetail.toLowerCase()) return primary;
    return `${primary} · ${osDetail}`;
  }
  return primary ?? osDetail;
}

export function formatAppDetail(session: DaemonSessionSummary, t: Translate): string {
  const kind = formatAppKindLabel(session, t);
  return session.appVersion ? `${kind} ${session.appVersion}` : kind;
}

export interface SessionStatus {
  isReconnecting: boolean;
  tone: "online" | "warning";
  label: string | undefined;
}

/** A session the host keeps with no sockets is a client that dropped and has not come back yet. */
export function describeSessionStatus(
  session: Pick<DaemonSessionSummary, "socketCount">,
  t: Translate,
): SessionStatus {
  const isReconnecting = session.socketCount === 0;
  return {
    isReconnecting,
    tone: isReconnecting ? "warning" : "online",
    label: isReconnecting ? t("devices.status.reconnecting") : undefined,
  };
}

export function formatAuthMethodLabel(
  authMethod: string | null | undefined,
  t: Translate,
): string | null {
  switch (authMethod) {
    case "local_credential":
      return t("devices.auth.localMachine");
    case "password":
    case "header_bearer":
      return t("devices.auth.password");
    case "unprotected":
      return t("devices.auth.openAccess");
    case "device_key":
      return t("devices.auth.deviceKey");
    case "agent_credential":
      return t("devices.auth.agent");
    case "hub":
      return t("devices.auth.hub");
    case "plugin":
      return t("devices.kind.plugin");
    default:
      return null;
  }
}

export type PermissionSummary =
  | { kind: "full" }
  | { kind: "read_only" }
  | { kind: "count"; count: number };

const READ_ONLY_PERMISSIONS: ReadonlySet<DaemonPermission> = new Set([
  "daemon.read",
  "workspace.read",
]);

export function summarizePermissions(permissions: readonly DaemonPermission[]): PermissionSummary {
  const unique = new Set(permissions);
  if (unique.size >= DAEMON_PERMISSIONS.length) {
    return { kind: "full" };
  }
  if (unique.size > 0 && [...unique].every((permission) => READ_ONLY_PERMISSIONS.has(permission))) {
    return { kind: "read_only" };
  }
  return { kind: "count", count: unique.size };
}

export type ConnectedDuration =
  | { kind: "just_now" }
  | { kind: "minutes" | "hours" | "days"; count: number };

export function formatConnectedDuration(
  isoTimestamp: string,
  nowMs = Date.now(),
): ConnectedDuration | null {
  const parsedMs = Date.parse(isoTimestamp);
  if (!Number.isFinite(parsedMs)) return null;
  const elapsedSeconds = Math.max(0, Math.floor((nowMs - parsedMs) / 1000));
  if (elapsedSeconds < 60) return { kind: "just_now" };
  const minutes = Math.floor(elapsedSeconds / 60);
  if (minutes < 60) return { kind: "minutes", count: minutes };
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return { kind: "hours", count: hours };
  return { kind: "days", count: Math.floor(hours / 24) };
}

export function formatDurationLabel(
  isoTimestamp: string | null | undefined,
  nowMs: number,
  t: Translate,
): string | null {
  if (!isoTimestamp) return null;
  const duration = formatConnectedDuration(isoTimestamp, nowMs);
  if (!duration) return null;
  if (duration.kind === "just_now") return t("devices.time.justNow");
  if (duration.kind === "minutes") return t("devices.time.minutesAgo", { count: duration.count });
  if (duration.kind === "hours") return t("devices.time.hoursAgo", { count: duration.count });
  return t("devices.time.daysAgo", { count: duration.count });
}
