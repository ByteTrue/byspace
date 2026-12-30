import { createContext, useContext, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/ui/badge";
import {
  SettingsCard,
  SettingsCollapsibleRow,
  SettingsRow,
  SettingsSection,
} from "@/components/settings";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import type { LiveClients } from "./access-model";
import type { DaemonPermission } from "@/protocol/daemon-permissions";
import type { DaemonSessionSummary } from "@/protocol/messages";
import {
  describeSessionStatus,
  formatAppDetail,
  formatAuthMethodLabel,
  formatDeviceDetail,
  formatDurationLabel,
  formatSessionHint,
  formatSessionTitle,
  formatTransportLabel,
  summarizePermissions,
} from "./device-display";

export type ConnectedClientsCardState =
  | { status: "loading" }
  | { status: "ready"; sessions: readonly DaemonSessionSummary[] }
  | { status: "error"; message: string }
  | { status: "unavailable"; reason: "unsupported" | "forbidden" };

function ScopePill({ permissions }: { permissions: readonly DaemonPermission[] }) {
  const { t } = useTranslation();
  const summary = summarizePermissions(permissions);
  let label: string;
  if (summary.kind === "full") {
    label = t("devices.scopes.fullAccess");
  } else if (summary.kind === "read_only") {
    label = t("devices.scopes.readOnly");
  } else if (summary.count === 1) {
    label = t("devices.scopes.countOne");
  } else {
    label = t("devices.scopes.countOther", { count: summary.count });
  }
  return <Badge variant="secondary">{label}</Badge>;
}

function AccessDetailRow({
  sessionId,
  permissions,
}: {
  sessionId: string;
  permissions: readonly DaemonPermission[];
}) {
  const { t } = useTranslation();
  const summary = summarizePermissions(permissions);
  if (summary.kind === "full") {
    return (
      <SettingsRow
        label={t("devices.details.permissions")}
        hint={t("devices.scopes.fullAccess")}
        testID={`devices-client-permissions-${sessionId}`}
      />
    );
  }
  return (
    <SettingsRow
      label={t("devices.details.permissions")}
      testID={`devices-client-permissions-${sessionId}`}
    >
      {permissions.length > 0 ? (
        <div className="flex flex-wrap justify-end gap-1.5">
          {permissions.map((permission) => (
            <Badge key={permission} variant="secondary">
              {permission}
            </Badge>
          ))}
        </div>
      ) : (
        <span className="text-xs text-muted-foreground">{t("devices.scopes.none")}</span>
      )}
    </SettingsRow>
  );
}

function ConnectedClientRow({
  session,
  viaHostName,
  nowMs,
}: {
  session: DaemonSessionSummary;
  viaHostName: string | null;
  nowMs: number;
}) {
  const { t } = useTranslation();
  const status = describeSessionStatus(session, t);
  const authLabel = formatAuthMethodLabel(session.authMethod, t);
  const connectedLabel = formatDurationLabel(session.connectedAt, nowMs, t);
  const deviceDetail = formatDeviceDetail(session);
  const appDetail = formatAppDetail(session, t);
  const connectionLabel = formatTransportLabel(session.transport, viaHostName, t);
  const accountDetail = session.accountLabel ?? session.accountId ?? session.principalId;
  const leading = useMemo(
    () => (
      <span
        className={
          status.isReconnecting
            ? "size-1.5 shrink-0 rounded-full bg-status-warning"
            : "size-1.5 shrink-0 rounded-full bg-status-success"
        }
        data-testid={`devices-client-status-${session.sessionId}`}
      />
    ),
    [session.sessionId, status.isReconnecting],
  );
  const trailing = useMemo(
    () =>
      status.isReconnecting ? (
        <Badge data-testid={`devices-client-reconnecting-${session.sessionId}`}>
          {t("devices.status.reconnecting")}
        </Badge>
      ) : (
        <ScopePill permissions={session.permissions} />
      ),
    [session.permissions, session.sessionId, status.isReconnecting, t],
  );
  return (
    <SettingsCollapsibleRow
      label={formatSessionTitle(session, t)}
      hint={formatSessionHint(session, viaHostName, t)}
      leading={leading}
      trailing={trailing}
      testID={`devices-client-${session.sessionId}`}
    >
      <SettingsRow
        label={t("devices.details.account")}
        hint={accountDetail}
        testID={`devices-client-account-${session.sessionId}`}
      />
      {deviceDetail ? (
        <SettingsRow
          label={t("devices.details.device")}
          hint={deviceDetail}
          testID={`devices-client-device-${session.sessionId}`}
        />
      ) : null}
      <SettingsRow
        label={t("devices.details.app")}
        hint={appDetail}
        testID={`devices-client-app-${session.sessionId}`}
      />
      <SettingsRow
        label={t("devices.details.connection")}
        hint={connectionLabel}
        testID={`devices-client-connection-${session.sessionId}`}
      />
      {session.remoteIp ? (
        <SettingsRow
          label={t("devices.details.ipAddress")}
          hint={session.remoteIp}
          testID={`devices-client-ip-${session.sessionId}`}
        />
      ) : null}
      {authLabel ? (
        <SettingsRow
          label={t("devices.details.auth")}
          hint={authLabel}
          testID={`devices-client-auth-${session.sessionId}`}
        />
      ) : null}
      <AccessDetailRow sessionId={session.sessionId} permissions={session.permissions} />
      {connectedLabel ? (
        <SettingsRow
          label={t("devices.details.connected")}
          hint={connectedLabel}
          testID={`devices-client-connected-${session.sessionId}`}
        />
      ) : null}
    </SettingsCollapsibleRow>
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
  const hostNameBySessionId = useMemo(() => {
    const names = new Map<string, string | null>();
    if (state.status !== "ready") return names;
    for (const session of state.sessions) {
      if (session.servesHostLink) names.set(session.sessionId, session.name);
    }
    return names;
  }, [state]);
  if (state.status === "loading") {
    return <SettingsRow label={t("devices.connected.loading")} testID="devices-clients-loading" />;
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
        <ConnectedClientRow
          key={session.sessionId}
          session={session}
          viaHostName={
            session.viaSessionId ? (hostNameBySessionId.get(session.viaSessionId) ?? null) : null
          }
          nowMs={nowMs}
        />
      ))}
    </>
  );
}

// The daemon keeps one client subscription per connection. Both cards and
// the access impact sheet must read the same observation.
export const ConnectedClientsContext = createContext<LiveClients>({ status: "loading" });

export function useConnectedClientsState(
  serverId: string,
  serverInfo: { permissions?: readonly DaemonPermission[] } | null,
  isOnline: boolean,
): LiveClients {
  const connection = useHostRuntimeConnection(serverId);
  const epoch = useHostRuntimeSnapshot(serverId)?.connectionEpoch;
  const canView =
    serverInfo?.permissions === undefined || serverInfo.permissions.includes("access.manage");
  const enabled = isOnline && serverInfo !== null && canView;
  const observation = useMemo(() => ({ connection, enabled, epoch }), [connection, enabled, epoch]);
  const [remote, setRemote] = useState<{
    observation: typeof observation;
    state: LiveClients;
  } | null>(null);

  useEffect(() => {
    if (!enabled || !connection) return;
    let active = true;
    let subscriptionId: string | null = null;
    const early = new Map<string, readonly DaemonSessionSummary[]>();
    const publish = (sessions: readonly DaemonSessionSummary[]) =>
      setRemote({ observation, state: { status: "ready", sessions } });
    const unsubscribe = connection.on("daemon.clients.changed", ({ payload }) => {
      if (!active) return;
      if (subscriptionId === null) early.set(payload.subscriptionId, payload.sessions);
      else if (payload.subscriptionId === subscriptionId) publish(payload.sessions);
    });
    const load = async () => {
      try {
        const payload = await connection.listConnectedClients({ observe: true });
        if (!active) return;
        subscriptionId = payload.subscriptionId ?? null;
        publish((subscriptionId && early.get(subscriptionId)) || payload.sessions);
        early.clear();
      } catch (error: unknown) {
        if (!active) return;
        setRemote({
          observation,
          state: {
            status: "error",
            message: error instanceof Error ? error.message : String(error),
          },
        });
      }
    };
    void load();
    return () => {
      active = false;
      unsubscribe();
      void connection.listConnectedClients({ observe: false }).catch(() => undefined);
    };
  }, [connection, enabled, observation]);

  if (!canView) return { status: "unavailable", reason: "forbidden" };
  return remote?.observation === observation ? remote.state : { status: "loading" };
}

export function ConnectedClientsSection() {
  const { t } = useTranslation();
  const state = useContext(ConnectedClientsContext);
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
