import type { ServerInfoStatusPayload } from "@/protocol/server-info";
import type { HostRuntimeSnapshot } from "@/runtime/host-runtime";
import { probeLatencyMs, type ConnectionProbeState } from "@/runtime/connection-selection";
import type { HostConnection, HostProfile } from "@/types/host-connection";
import { classifyConnectionFailure } from "@/hosts/connection-failure";

interface DiagnosticEntry {
  label: string;
  value: string;
}

export function formatDiagnosticSection(title: string, entries: DiagnosticEntry[]): string {
  return [title, ...entries.map((entry) => `  ${entry.label}: ${entry.value}`)].join("\n");
}

export function formatAppDiagnosticHeader(input: {
  appVersion: string | null;
  platform: string;
  isDesktopApp: boolean;
  hostCount: number;
}): string {
  return formatDiagnosticSection("BySpace app diagnostics", [
    { label: "Collected at", value: new Date().toISOString() },
    { label: "App version", value: input.appVersion ?? "unknown" },
    { label: "Platform", value: input.platform },
    { label: "Desktop app", value: String(input.isDesktopApp) },
    { label: "Saved hosts", value: String(input.hostCount) },
  ]);
}

function failureForDiagnostic(snapshot: HostRuntimeSnapshot | null) {
  if (snapshot?.lastFailure) return snapshot.lastFailure;
  if (!snapshot?.lastError) return null;
  return classifyConnectionFailure(
    { message: snapshot.lastError },
    {
      connectionType: snapshot.activeConnection?.type ?? null,
      helloRejection: snapshot.helloRejection ?? null,
    },
  );
}

function addFailureDiagnosticEntries(
  entries: DiagnosticEntry[],
  failure: NonNullable<ReturnType<typeof failureForDiagnostic>>,
  snapshot: HostRuntimeSnapshot | null,
): void {
  entries.push({ label: "Failure kind", value: failure.kind });
  entries.push({ label: "Failure phase", value: failure.phase });
  if (failure.transport) entries.push({ label: "Failure transport", value: failure.transport });
  if (failure.message && failure.message !== snapshot?.lastError) {
    entries.push({ label: "Failure message", value: failure.message });
  }
  if (
    failure.reason &&
    failure.reason !== failure.message &&
    failure.reason !== snapshot?.lastError
  ) {
    entries.push({ label: "Failure reason", value: failure.reason });
  }
  if (failure.closeCode !== null) {
    entries.push({ label: "Failure close code", value: String(failure.closeCode) });
  }
  if (failure.closeReason) {
    entries.push({ label: "Failure close reason", value: failure.closeReason });
  }
  if (failure.helloRejection) {
    entries.push({
      label: "Host refusal",
      value: [failure.helloRejection.reason, failure.helloRejection.message ?? null]
        .filter(Boolean)
        .join(" — "),
    });
  }
  if (failure.relayHealth) {
    entries.push({
      label: "Relay health probe",
      value: [
        failure.relayHealth.reachable ? "reachable" : "unreachable",
        failure.relayHealth.status !== null && failure.relayHealth.status !== undefined
          ? `status=${failure.relayHealth.status}`
          : null,
        failure.relayHealth.error ?? null,
      ]
        .filter(Boolean)
        .join(" — "),
    });
  }
}

function hostDiagnosticEntries(
  host: HostProfile,
  snapshot: HostRuntimeSnapshot | null,
  failure: ReturnType<typeof failureForDiagnostic>,
): DiagnosticEntry[] {
  const entries: DiagnosticEntry[] = [
    { label: "Server ID", value: host.serverId },
    { label: "Status", value: snapshot?.connectionStatus ?? "not started" },
    {
      label: "Active connection",
      value: snapshot?.activeConnection
        ? describeConnectionKind(snapshot.activeConnection.type)
        : "none",
    },
    { label: "Last online", value: snapshot?.lastOnlineAt ?? "unknown" },
    { label: "Last error", value: snapshot?.lastError ?? "none" },
    {
      label: "Agent directory",
      value: snapshot?.agentDirectoryStatus ?? "unknown",
    },
  ];
  if (failure) addFailureDiagnosticEntries(entries, failure, snapshot);
  return entries;
}

function probeFailureForConnection(connection: HostConnection, probe: ConnectionProbeState | null) {
  if (probe?.status !== "unavailable") return null;
  if (probe.failureInfo) return probe.failureInfo;
  if (!probe.failure) return null;
  return classifyConnectionFailure({ message: probe.failure }, { connectionType: connection.type });
}

function formatHostConnectionDiagnostic(
  connection: HostConnection,
  index: number,
  snapshot: HostRuntimeSnapshot | null,
): DiagnosticEntry {
  const probe = snapshot?.probeByConnectionId.get(connection.id) ?? null;
  const isActive = snapshot?.activeConnectionId === connection.id;
  const probeFailure = probeFailureForConnection(connection, probe);
  const latencyMs = probeLatencyMs(probe ?? undefined);
  return {
    label: `Connection ${index + 1}`,
    value: [
      describeConnectionKind(connection.type),
      isActive ? "active" : "inactive",
      probe ? `probe=${probe.status}` : "probe=unknown",
      latencyMs !== null ? `latency=${Math.round(latencyMs)}ms` : null,
      probe?.status === "unavailable" && probe.failure
        ? `failure=${probeFailure?.kind ?? "unknown"}, detail=${probe.failure}`
        : null,
    ]
      .filter(Boolean)
      .join(", "),
  };
}

export function formatHostRuntimeSection(input: {
  host: HostProfile;
  snapshot: HostRuntimeSnapshot | null;
}): string {
  const { host, snapshot } = input;
  const failure = failureForDiagnostic(snapshot);
  const entries = hostDiagnosticEntries(host, snapshot, failure);
  const connectionRows = host.connections.map((connection, index) =>
    formatHostConnectionDiagnostic(connection, index, snapshot),
  );
  return formatDiagnosticSection(`Host: ${host.label}`, [...entries, ...connectionRows]);
}

export function formatServerInfoSection(serverInfo: ServerInfoStatusPayload | null): string {
  if (!serverInfo) {
    return formatDiagnosticSection("Server info", [{ label: "Status", value: "not received" }]);
  }

  const features = serverInfo.features ? Object.keys(serverInfo.features).sort() : [];
  return formatDiagnosticSection("Server info", [
    { label: "Server ID", value: serverInfo.serverId },
    { label: "Hostname", value: serverInfo.hostname ?? "unknown" },
    { label: "Version", value: serverInfo.version ?? "unknown" },
    { label: "Features", value: features.length > 0 ? features.join(", ") : "none" },
  ]);
}

export function describeConnectionKind(type: HostConnection["type"] | string): string {
  switch (type) {
    case "directTcp":
      return "direct TCP";
    case "directSocket":
      return "local socket";
    case "directPipe":
      return "local pipe";
    case "relay":
      return "relay";
    case "remoteSsh":
      return "remote SSH";
    case "routed":
      return "routed";
    default:
      return "unknown";
  }
}

export function redactAppDiagnosticReport(report: string, hosts: HostProfile[]): string {
  let redacted = report
    .replace(/\bbyspace:\/\/\S+/gi, "byspace://[redacted]")
    .replace(/(#(?:offer|connect)=)[^\s"']+/gi, "$1[redacted]")
    .replace(/\b(?:preimage|grant)\.v1\.[^\s"']+/gi, "[redacted]")
    .replace(/\brt-[a-z2-7]{20,}\b/gi, "rt-[redacted]")
    .replace(/\bbyspace_inv_[A-Za-z0-9_-]+/g, "[redacted]");
  for (const value of collectSensitiveHostValues(hosts)) {
    redacted = redacted.split(value).join("[redacted]");
  }
  return redacted
    .replace(
      /([?&](?:password|invite|token|secret|key|publicKey|daemonPublicKeyB64|route|routeId|routeSecret|preimage|grant)=)[^&\s"']+/gi,
      "$1[redacted]",
    )
    .replace(
      /(["']?(?:password|invite|token|secret|authorization|api[_-]?key|daemonPublicKeyB64|relayKey|routeId|routeSecret|secretB64Url|preimage|grant|publicKey)["']?\s*[:=]\s*)("[^"]+"|'[^']+'|[^\s,}]+)/gi,
      "$1[redacted]",
    );
}

function collectSensitiveHostValues(hosts: HostProfile[]): string[] {
  const values = new Set<string>();
  for (const host of hosts) {
    if (host.password) values.add(host.password);
    for (const connection of host.connections) {
      values.add(connection.id);
      if (connection.type === "directTcp") {
        values.add(connection.endpoint);
      } else if (connection.type === "directSocket" || connection.type === "directPipe") {
        values.add(connection.path);
      } else if (connection.type === "relay") {
        values.add(connection.relayEndpoint);
        values.add(connection.daemonPublicKeyB64);
      } else if (connection.type === "remoteSsh") {
        values.add(connection.host);
      } else if (connection.type === "routed") {
        values.add(connection.originServerId);
      }
      for (const key of ["routeId", "routeSecret", "preimage", "grant", "secretB64Url"]) {
        const value = Reflect.get(connection, key);
        if (typeof value === "string" && value.trim().length > 0) {
          values.add(value);
        }
      }
    }
  }
  return [...values].filter((value) => value.trim().length > 0);
}
