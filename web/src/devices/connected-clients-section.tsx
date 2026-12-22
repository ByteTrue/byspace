import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/ui/badge";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore, type DaemonServerInfo } from "@/stores/session-store";
import type { DaemonSessionSummary } from "@/protocol/messages";
import {
  formatAuthMethodLabel,
  formatDurationLabel,
  formatSessionHint,
  formatSessionTitle,
  summarizePermissions,
} from "./device-display";

export type ConnectedClientsCardState =
  | { status: "loading" }
  | { status: "ready"; sessions: readonly DaemonSessionSummary[] }
  | { status: "error"; message: string }
  | { status: "unavailable"; reason: "unsupported" | "forbidden" };

function ScopePill({ session }: { session: DaemonSessionSummary }) {
  const { t } = useTranslation();
  const summary = summarizePermissions(session.permissions);
  let label: string;
  if (summary.kind === "full") {
    label = t("devices.scopes.fullAccess");
  } else if (summary.kind === "read_only") {
    label = t("devices.scopes.readOnly");
  } else {
    label = t("devices.scopes.countOther", { count: summary.count });
  }
  return <Badge variant="secondary">{label}</Badge>;
}

function ConnectedClientRow({ session, nowMs }: { session: DaemonSessionSummary; nowMs: number }) {
  const { t } = useTranslation();
  const reconnecting = session.socketCount === 0;
  const authLabel = formatAuthMethodLabel(session.authMethod, t);
  const connectedLabel = formatDurationLabel(session.connectedAt, nowMs, t);
  const hint = [formatSessionHint(session, null, t), authLabel, connectedLabel]
    .filter((part): part is string => Boolean(part))
    .join(" · ");
  const trailing = useMemo(
    () =>
      reconnecting ? (
        <Badge>{t("devices.status.reconnecting")}</Badge>
      ) : (
        <ScopePill session={session} />
      ),
    [reconnecting, session, t],
  );
  const leading = useMemo(
    () => (
      <span
        className={
          reconnecting
            ? "size-1.5 shrink-0 rounded-full bg-status-warning"
            : "size-1.5 shrink-0 rounded-full bg-status-success"
        }
        data-testid={`devices-client-status-${session.sessionId}`}
      />
    ),
    [reconnecting, session.sessionId],
  );
  return (
    <SettingsRow
      label={formatSessionTitle(session, t)}
      hint={hint}
      leading={leading}
      right={trailing}
      testID={`devices-client-${session.sessionId}`}
    />
  );
}

export function ConnectedClientsCard({
  state,
  nowMs = Date.now(),
}: {
  state: ConnectedClientsCardState;
  nowMs?: number;
}) {
  const { t } = useTranslation();
  if (state.status === "loading") {
    return <SettingsRow label={t("devices.connected.loading")} testID="devices-clients-loading" />;
  }
  if (state.status === "unavailable" && state.reason === "unsupported") {
    return (
      <SettingsRow
        label={t("devices.connected.updateTitle")}
        hint={t("devices.connected.updateHint")}
        testID="devices-clients-unsupported"
      />
    );
  }
  if (state.status === "unavailable") {
    return (
      <SettingsRow
        label={t("devices.connected.permissionTitle")}
        hint={t("devices.connected.permissionHint")}
        testID="devices-clients-forbidden"
      />
    );
  }
  if (state.status === "error") {
    return (
      <SettingsRow
        label={t("devices.connected.errorTitle")}
        error={state.message}
        testID="devices-clients-error"
      />
    );
  }
  if (state.sessions.length === 0) {
    return <SettingsRow label={t("devices.connected.empty")} testID="devices-clients-empty" />;
  }
  return (
    <>
      {state.sessions.map((session) => (
        <ConnectedClientRow key={session.sessionId} session={session} nowMs={nowMs} />
      ))}
    </>
  );
}

export function useConnectedClientsState(
  serverId: string,
  serverInfo: DaemonServerInfo | null,
  isOnline: boolean,
): ConnectedClientsCardState {
  const connection = useHostRuntimeConnection(serverId);
  const supports = serverInfo?.features?.connectedClients === true;
  const canView =
    serverInfo?.permissions === undefined || serverInfo.permissions.includes("access.manage");
  const enabled = isOnline && serverInfo !== null && supports && canView;
  const [remote, setRemote] = useState<ConnectedClientsCardState>({ status: "loading" });

  useEffect(() => {
    if (!enabled || !connection) {
      setRemote({ status: "loading" });
      return;
    }
    let active = true;
    let subscriptionId: string | null = null;
    let changedSeen = false;
    const unsubscribe = connection.on("daemon.clients.changed", (message) => {
      if (!active) return;
      if (subscriptionId !== null && message.payload.subscriptionId !== subscriptionId) return;
      changedSeen = true;
      setRemote({ status: "ready", sessions: message.payload.sessions });
    });
    void connection
      .listConnectedClients({ observe: true })
      .then((payload) => {
        if (!active) return undefined;
        subscriptionId = payload.subscriptionId ?? null;
        if (!changedSeen) {
          setRemote({ status: "ready", sessions: payload.sessions });
        }
        return undefined;
      })
      .catch((error: unknown) => {
        if (!active) return;
        setRemote({
          status: "error",
          message: error instanceof Error ? error.message : String(error),
        });
      });
    return () => {
      active = false;
      unsubscribe();
      void connection.listConnectedClients({ observe: false }).catch(() => undefined);
    };
  }, [connection, enabled]);

  if (serverInfo === null) return { status: "loading" };
  if (!supports) return { status: "unavailable", reason: "unsupported" };
  if (!canView) return { status: "unavailable", reason: "forbidden" };
  if (!isOnline) return { status: "loading" };
  return remote;
}

export function ConnectedClientsSection({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const snapshot = useHostRuntimeSnapshot(serverId);
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const isOnline = snapshot?.connectionStatus === "online";
  const state = useConnectedClientsState(serverId, serverInfo, isOnline);
  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 60_000);
    return () => window.clearInterval(timer);
  }, []);
  return (
    <SettingsSection title={t("devices.connected.title")}>
      <SettingsCard testID="devices-connected-clients-card">
        <ConnectedClientsCard state={state} nowMs={nowMs} />
      </SettingsCard>
    </SettingsSection>
  );
}
