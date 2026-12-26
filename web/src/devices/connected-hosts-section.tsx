import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  SettingsCard,
  SettingsCollapsibleRow,
  SettingsRow,
  SettingsSection,
} from "@/components/settings";
import type { HostDirectory, HostSummary, DaemonSessionSummary } from "@/protocol/messages";
import type { DaemonPermission } from "@/protocol/daemon-permissions";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { useConnectedClientsState } from "./connected-clients-section";
import {
  formatDurationLabel,
  formatSessionTitle,
  formatTransportLabel,
  summarizePermissions,
} from "./device-display";

const EMPTY_SESSIONS: readonly DaemonSessionSummary[] = [];

function hostStatusLabel(status: HostSummary["status"], t: TFunction): string | undefined {
  if (status === "connecting") return t("devices.status.connecting");
  if (status === "error") return t("devices.status.error");
  if (status === "disabled") return t("devices.status.disabled");
  if (status === "offline") return t("devices.status.offline");
  return undefined;
}

function ScopeSummary({ permissions }: { permissions: readonly DaemonPermission[] }) {
  const { t } = useTranslation();
  const summary = summarizePermissions(permissions);
  let label: string;
  if (summary.kind === "full") label = t("devices.scopes.fullAccess");
  else if (summary.kind === "read_only") label = t("devices.scopes.readOnly");
  else label = t("devices.access.deviceCount", { count: summary.count });
  return (
    <span className="text-xs text-muted-foreground" data-testid="connected-host-scope">
      {label}
    </span>
  );
}

function RoutedSessionRow({ session }: { session: DaemonSessionSummary }) {
  const { t } = useTranslation();
  return (
    <SettingsRow
      label={formatSessionTitle(session, t)}
      hint={t("devices.hosts.routedSession")}
      testID={`devices-routed-session-${session.sessionId}`}
    />
  );
}

function InboundHostRow({
  daemon,
  routedSessions,
  nowMs,
}: {
  daemon: DaemonSessionSummary;
  routedSessions: readonly DaemonSessionSummary[];
  nowMs: number;
}) {
  const { t } = useTranslation();
  const label = daemon.name ?? t("devices.hosts.unnamed");
  const transport = formatTransportLabel(daemon.transport, null, t);
  const hints = [t("devices.hosts.inbound"), transport];
  if (routedSessions.length > 0) {
    hints.push(t("devices.hosts.routedCount", { count: routedSessions.length }));
  }
  const connected = formatDurationLabel(daemon.connectedAt, nowMs, t);
  const routedRows = useMemo(
    () =>
      routedSessions.map((session) => (
        <RoutedSessionRow key={session.sessionId} session={session} />
      )),
    [routedSessions],
  );
  const details = useMemo(
    () => (
      <>
        {routedRows}
        {daemon.remoteIp ? (
          <SettingsRow label={t("devices.details.ipAddress")} hint={daemon.remoteIp} />
        ) : null}
        {daemon.appVersion ? (
          <SettingsRow label={t("devices.details.version")} hint={daemon.appVersion} />
        ) : null}
        {connected ? <SettingsRow label={t("devices.details.connected")} hint={connected} /> : null}
      </>
    ),
    [connected, daemon.appVersion, daemon.remoteIp, routedRows, t],
  );
  return (
    <SettingsCollapsibleRow
      label={label}
      summary={hints.join(" · ")}
      testID={`devices-inbound-host-${daemon.sessionId}`}
    >
      {details}
    </SettingsCollapsibleRow>
  );
}

function OutboundHostDetails({ host, nowMs }: { host: HostSummary; nowMs: number }) {
  const { t } = useTranslation();
  const connected = formatDurationLabel(host.connectedAt ?? host.lastOnlineAt, nowMs, t);
  return (
    <>
      {host.permissions && host.permissions.length > 0 ? (
        <SettingsRow label={t("devices.details.access")}>
          <ScopeSummary permissions={host.permissions} />
        </SettingsRow>
      ) : null}
      {host.error ? (
        <SettingsRow label={t("devices.details.error")} error={host.error.message} />
      ) : null}
      {host.version ? (
        <SettingsRow label={t("devices.details.version")} hint={host.version} />
      ) : null}
      {connected ? (
        <SettingsRow
          label={
            host.status === "online"
              ? t("devices.details.connected")
              : t("devices.details.lastSeen")
          }
          hint={connected}
        />
      ) : null}
    </>
  );
}

function OutboundHostRow({ host, nowMs }: { host: HostSummary; nowMs: number }) {
  const { t } = useTranslation();
  const label = host.label ?? host.serverId ?? host.targetDescription;
  const summary = hostStatusLabel(host.status, t);
  const details = useMemo(() => <OutboundHostDetails host={host} nowMs={nowMs} />, [host, nowMs]);
  return (
    <SettingsCollapsibleRow
      label={label}
      summary={
        summary
          ? `${summary} · ${t("devices.hosts.outbound")}`
          : `${t("devices.hosts.outbound")} · ${host.targetDescription}`
      }
      testID={`devices-outbound-host-${host.registrationId}`}
    >
      {details}
    </SettingsCollapsibleRow>
  );
}

export function ConnectedHostsSection({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId)?.host ?? null;
  const snapshot = useHostRuntimeSnapshot(serverId);
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const isOnline = snapshot?.connectionStatus === "online";
  const supportsHosts = serverInfo?.features?.connectedHosts === true;
  const clientsState = useConnectedClientsState(serverId, serverInfo, isOnline);
  const [directory, setDirectory] = useState<HostDirectory | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 60_000);
    return () => window.clearInterval(timer);
  }, []);

  useEffect(() => {
    if (!connection || !isOnline || !supportsHosts) {
      setDirectory(null);
      return undefined;
    }
    let active = true;
    let subscriptionId: string | null = null;
    const unsubscribe = connection.on("hosts.changed", (message) => {
      if (!active) return;
      if (subscriptionId !== null && message.payload.subscriptionId !== subscriptionId) return;
      setDirectory(message.payload.directory);
    });
    void connection
      .observeHosts()
      .then((result) => {
        if (!active) return undefined;
        subscriptionId = result.subscriptionId ?? null;
        setDirectory(result.directory);
        return undefined;
      })
      .catch(() => {
        if (active) setDirectory(null);
      });
    return () => {
      active = false;
      unsubscribe();
      void connection.releaseHosts().catch(() => undefined);
    };
  }, [connection, isOnline, supportsHosts]);

  const sessions = clientsState.status === "ready" ? clientsState.sessions : EMPTY_SESSIONS;
  const inboundDaemons = useMemo(
    () => sessions.filter((session) => session.servesHostLink === true),
    [sessions],
  );
  const routedByHostSessionId = useMemo(() => {
    const grouped = new Map<string, DaemonSessionSummary[]>();
    for (const session of sessions) {
      if (!session.viaSessionId) continue;
      const existing = grouped.get(session.viaSessionId);
      if (existing) existing.push(session);
      else grouped.set(session.viaSessionId, [session]);
    }
    return grouped;
  }, [sessions]);
  const outboundHosts = directory?.hosts ?? [];
  if (!isOnline || (inboundDaemons.length === 0 && outboundHosts.length === 0)) return null;

  const inboundRows = inboundDaemons.map((daemon) => (
    <InboundHostRow
      key={daemon.sessionId}
      daemon={daemon}
      routedSessions={routedByHostSessionId.get(daemon.sessionId) ?? EMPTY_SESSIONS}
      nowMs={nowMs}
    />
  ));
  const outboundRows = outboundHosts.map((host) => (
    <OutboundHostRow key={host.registrationId} host={host} nowMs={nowMs} />
  ));

  return (
    <SettingsSection title={t("devices.hosts.title")}>
      <SettingsCard testID="devices-connected-hosts-card">
        {inboundRows}
        {outboundRows}
      </SettingsCard>
    </SettingsSection>
  );
}
