// Port of archive/expo-app:packages/app/src/screens/settings/host-page.tsx: a host's Host, Connections and Agents pages; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/host-page.py; edit it directly.
import { ArrowRightLeft, Globe, Monitor, RotateCw } from "lucide-react";
import type { TFunction } from "i18next";
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";
import { AgentProfilesPage } from "@/agent-profiles/settings/agent-profiles-section";
import { AgentSkillsSection } from "@/agent-skills";
import { ChiefMemorySection } from "@/settings/chief-memory-section";
import { ChiefRoutingSection } from "@/settings/chief-routing-section";
import { RestartRecoverySection } from "@/settings/restart-recovery-section";
import { IdleRuntimeCleanupSection } from "@/settings/idle-runtime-cleanup-section";
import { McpHubSettings } from "@/mcp-hub/settings";
import { McpServerSettings } from "@/mcp-server/settings-page";
import { HostUsageSection } from "@/provider-settings/host-usage-section";
import {
  ProviderHeaderAddButton,
  ProviderList,
  ProviderRefreshButton,
  useProviderListRefresh,
} from "@/provider-settings/provider-list";
import { openProviderSettings } from "@/navigation/settings-navigation";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { SettingsTextArea } from "@/widgets/settings-textarea";
import { Button } from "@/ui/button";
import { Badge } from "@/ui/badge";
import { Switch } from "@/ui/switch";
import { DefaultShellSection } from "@/settings/default-shell-section";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { NetworkSection } from "@/settings/network-section";
import { DevicesAccessControlSection } from "@/devices/access-control-section";
import { DevicesAccessSection } from "@/devices/devices-access-section";
import { PairDeviceHeaderAction } from "@/devices/pair-device-header-action";
import { canManageAccess, canManageDaemon } from "@/devices/access-model";
import {
  ConnectedClientsContext,
  ConnectedClientsSection,
  useConnectedClientsState,
} from "@/devices/connected-clients-section";
import { ConnectedHostsSection } from "@/devices/connected-hosts-section";
import { TailscaleSection } from "@/devices/ways-to-connect";
import { DaemonUpdateCard } from "@/settings/daemon-update-card";
import { DaemonConfigGate } from "@/settings/daemon-config-gate";
import { resolveHostDisplayConnection } from "@/hosts/connection-display";
import { classifyConnectionFailure, type ConnectionFailure } from "@/hosts/connection-failure";
import { ConnectionFailureDetails } from "@/hosts/connection-failure-details";
import { HostRefusalAlert } from "@/hosts/host-refusal-alert";
import { useActiveRefusalHost } from "@/hosts/host-refusal-sheet-state";
import { useIsFocused } from "@/platform/route-focus";
import { DaemonLifecycleSection } from "@/settings/daemon-lifecycle-section";
import { MetadataGenerationPage } from "@/settings/metadata-generation-page";
import {
  activeConnectionForConnection,
  getHostRuntimeStore,
  isHostRuntimeConnected,
  useHostRuntimeConnection,
  useHostRuntimeIsConnected,
  useHostRuntimeSnapshot,
  useHosts,
  type ActiveConnection,
} from "@/runtime/host-runtime";
import { useIsCompactFormFactor } from "@/constants/layout";
import { SettingsCard, SettingsRow } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useSessionStore } from "@/stores/session-store";
import type { HostProfile } from "@/types/host-connection";
import { confirmDialog } from "@/utils/confirm-dialog";
import { formatConnectionStatus, getConnectionStatusTone } from "@/utils/daemons";
import type { Theme } from "@/styles/theme";
import { restartDaemonFromSettings } from "@/settings/daemon-restart";
import { useThemeObject } from "@/app/theme-object";
import { showAlert } from "@/platform/alert";
import { ItemGroup } from "@/ui/item";

export { ConnectionsSection } from "@/settings/connections-section";

interface HostConnectionBadge {
  icon: React.ReactNode;
  text: string;
}

function formatActiveConnectionBadge(
  activeConnection: ActiveConnection | null,
  theme: Theme,
  t: TFunction,
  originLabel?: string | null,
): HostConnectionBadge | null {
  if (!activeConnection) return null;
  if (activeConnection.type === "relay") {
    const label = activeConnection.label?.trim();
    return {
      icon: <Globe size={theme.iconSize.sm} color={theme.colors.foregroundMuted} />,
      text: label
        ? `${t("settings.host.badges.relay")} · ${label}`
        : t("settings.host.badges.relay"),
    };
  }
  if (activeConnection.type === "routed") {
    const label = originLabel?.trim();
    return {
      icon: <ArrowRightLeft size={theme.iconSize.sm} color={theme.colors.foregroundMuted} />,
      text: label
        ? `${t("settings.host.connectionKinds.routed")} · ${label}`
        : t("settings.host.connectionKinds.routed"),
    };
  }
  return {
    icon: <Monitor size={theme.iconSize.sm} color={theme.colors.foregroundMuted} />,
    text: activeConnection.display,
  };
}

function formatDaemonVersionBadge(version: string | null): string | null {
  const trimmed = version?.trim();
  if (!trimmed) return null;
  return trimmed.startsWith("v") ? trimmed : `v${trimmed}`;
}

function useHostProfile(serverId: string): HostProfile | null {
  const daemons = useHosts();
  return daemons.find((entry) => entry.serverId === serverId) ?? null;
}

function HostNotFound() {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col">
      <ItemGroup className="items-center p-4">
        <span className="text-sm leading-[normal] text-muted-foreground">
          {t("settings.host.notFound")}
        </span>
      </ItemGroup>
    </div>
  );
}

function HostStatusBadges({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const snapshot = useHostRuntimeSnapshot(serverId);
  const hosts = useHosts();
  const daemonVersion = useSessionStore(
    (state) => state.sessions[serverId]?.serverInfo?.version ?? null,
  );

  const connectionStatus = snapshot?.connectionStatus ?? "connecting";
  const hostProfile = hosts.find((candidate) => candidate.serverId === serverId) ?? null;
  const pinnedConnection = hostProfile?.pinnedConnectionId
    ? resolveHostDisplayConnection(hostProfile)
    : null;
  const activeConnection =
    snapshot?.activeConnection ??
    (pinnedConnection ? activeConnectionForConnection(pinnedConnection) : null);
  const originLabel =
    activeConnection?.type === "routed"
      ? (hosts.find((candidate) => candidate.serverId === activeConnection.endpoint)?.label ?? null)
      : null;
  const statusLabel = formatConnectionStatus(connectionStatus);
  const statusTone = getConnectionStatusTone(connectionStatus);
  let statusClassName: string | undefined;
  let statusDotColor = theme.colors.foregroundMuted;
  if (statusTone === "success") {
    statusClassName = "text-status-success";
    statusDotColor = theme.colors.statusDotSuccess;
  } else if (statusTone === "warning") {
    statusClassName = "text-status-warning";
    statusDotColor = theme.colors.statusDotWarning;
  } else if (statusTone === "error") {
    statusClassName = "text-status-danger";
    statusDotColor = theme.colors.statusDotDanger;
  }
  const connectionBadge = formatActiveConnectionBadge(activeConnection, theme, t, originLabel);
  const versionBadgeText = formatDaemonVersionBadge(daemonVersion);
  const statusDotStyle = useMemo(() => ({ backgroundColor: statusDotColor }), [statusDotColor]);
  const statusLeading = useMemo(
    () => <span className="size-1.5 shrink-0 rounded-full" style={statusDotStyle} />,
    [statusDotStyle],
  );

  return (
    <div
      className="mb-6 flex flex-row flex-wrap items-center gap-1"
      data-testid="host-page-identity"
    >
      <Badge variant="secondary" className={statusClassName}>
        {statusLeading}
        {statusLabel}
      </Badge>
      {connectionBadge ? (
        <Badge variant="outline" className="max-w-[200px]">
          {connectionBadge.icon}
          <span className="truncate">{connectionBadge.text}</span>
        </Badge>
      ) : null}
      {versionBadgeText ? (
        <Badge variant="outline" className="max-w-[200px]">
          <span className="truncate">{versionBadgeText}</span>
        </Badge>
      ) : null}
    </div>
  );
}

function isUnsupportedRemoteSshHost(host: HostProfile | null): boolean {
  return (
    host !== null &&
    host.connections.length > 0 &&
    host.connections.every((connection) => connection.type === "remoteSsh")
  );
}

function resolveHostConnectionError(
  snapshot: ReturnType<typeof useHostRuntimeSnapshot>,
): { failure: ConnectionFailure; raw: string | null } | null {
  const raw =
    typeof snapshot?.lastError === "string" && snapshot.lastError.trim().length > 0
      ? snapshot.lastError.trim()
      : null;
  if (!raw && !snapshot?.lastFailure) return null;
  const failure =
    snapshot?.lastFailure ??
    classifyConnectionFailure(
      { message: raw ?? "" },
      {
        connectionType: snapshot?.activeConnection?.type ?? null,
        helloRejection: snapshot?.helloRejection ?? null,
      },
    );
  return { failure, raw };
}

function UnsupportedRemoteSshNotice({ t }: { t: (key: string) => string }) {
  return (
    <div
      className="mb-2 text-sm leading-[normal] text-muted-foreground"
      data-testid="host-connection-unsupported"
    >
      {t("settings.host.connections.remoteSshUnsupported")}
    </div>
  );
}

export function HostConnectionError({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const isFocused = useIsFocused();
  useActiveRefusalHost(serverId, isFocused);
  const snapshot = useHostRuntimeSnapshot(serverId);
  const host = useHostProfile(serverId);
  const hostName = host?.label.trim() || serverId;
  const handleRetry = useCallback(() => {
    void getHostRuntimeStore().runProbeCycleNow(serverId);
  }, [serverId]);

  if (isUnsupportedRemoteSshHost(host)) return <UnsupportedRemoteSshNotice t={t} />;
  if (snapshot?.helloRejection) {
    return (
      <div className="mb-2">
        <HostRefusalAlert
          serverId={serverId}
          hostName={hostName}
          rejection={snapshot.helloRejection}
          testID="host-connection-error"
        />
      </div>
    );
  }
  const error = resolveHostConnectionError(snapshot);
  if (!error) return null;
  return (
    <div className="mb-2" data-testid="host-connection-error">
      <ConnectionFailureDetails
        failure={error.failure}
        raw={error.raw}
        testID="host-connection-failure"
        onRetry={handleRetry}
      />
    </div>
  );
}

export function HostDevicesPage({ serverId }: { serverId: string }) {
  const host = useHostProfile(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <HostConnectionError serverId={serverId} />
      <HostDevicesBody key={serverId} serverId={serverId} />
    </div>
  );
}

function useDevicesHandshake(serverId: string, runtime: ReturnType<typeof useHostRuntimeSnapshot>) {
  const connection = runtime?.daemonConnection;
  const info = useSyncExternalStore(
    useCallback(
      (notify: () => void) => connection?.host.on("status", notify) ?? (() => {}),
      [connection],
    ),
    () => connection?.mcp.getLastServerInfoMessage() ?? null,
  );
  const online = runtime?.connectionStatus === "online";
  return online && info?.serverId === serverId ? info : null;
}

function HostDevicesBody({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const runtime = useHostRuntimeSnapshot(serverId);
  const live = useDevicesHandshake(serverId, runtime);
  // The session summary omits the account. Keep only the screen identity during a gap.
  const [previous, setPrevious] = useState<string | null>(null);
  const identity =
    live?.features?.daemonAccounts && live.currentAccount && live.permissions
      ? JSON.stringify([live.currentAccount.id, [...live.permissions].sort()])
      : null;
  const key = runtime?.helloRejection || live ? identity : previous;
  if (key !== previous) setPrevious(key);

  if (runtime?.helloRejection) return null;
  if (key) {
    return <AccountDevices key={key} live={live} serverId={serverId} />;
  }
  if (!live || live.features?.daemonAccounts) {
    return (
      <div
        role="status"
        className="p-4 text-sm text-muted-foreground"
        data-testid="devices-access-loading"
      >
        {runtime?.connectionStatus === "offline"
          ? t("workspace.terminal.hostDisconnected")
          : t("devices.access.loading")}
      </div>
    );
  }
  return <LegacyDevices serverId={serverId} live={live} />;
}

function LegacyDevices({
  serverId,
  live,
}: {
  serverId: string;
  live: NonNullable<ReturnType<typeof useDevicesHandshake>>;
}) {
  const clients = useConnectedClientsState(serverId, live, true);
  return (
    <ConnectedClientsContext.Provider value={clients}>
      <DevicesAccessSection serverId={serverId} />
      <PairDeviceHeaderAction serverId={serverId} />
      <ConnectedClientsSection />
      <TailscaleSection serverId={serverId} />
      <DaemonConfigGate serverId={serverId}>
        <NetworkSection serverId={serverId} />
      </DaemonConfigGate>
      <ConnectedHostsSection serverId={serverId} />
    </ConnectedClientsContext.Provider>
  );
}

function AccountDevices({
  serverId,
  live,
}: {
  serverId: string;
  live: ReturnType<typeof useDevicesHandshake>;
}) {
  const manage = live && canManageAccess(live.permissions);
  const manageHost = live && canManageDaemon(live.permissions);
  return (
    <DevicesAccessControlSection serverId={serverId} serverInfo={live} isOnline={Boolean(live)}>
      {manage || manageHost ? <TailscaleSection serverId={serverId} /> : null}
      {manage ? (
        <>
          <DaemonConfigGate serverId={serverId}>
            <NetworkSection serverId={serverId} />
          </DaemonConfigGate>
          <ConnectedHostsSection serverId={serverId} />
        </>
      ) : null}
    </DevicesAccessControlSection>
  );
}

export function HostToolsPage({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const host = useHostProfile(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      {isConnected ? (
        <DaemonConfigGate serverId={serverId}>
          <SettingsSection title={t("settings.host.tools.systemPromptSectionTitle")}>
            <AppendSystemPromptCard serverId={serverId} />
          </SettingsSection>
        </DaemonConfigGate>
      ) : (
        <ItemGroup className="items-center p-4">
          <span className="text-sm leading-[normal] text-muted-foreground">
            {t("settings.host.tools.unavailable")}
          </span>
        </ItemGroup>
      )}
      <AgentSkillsSection serverId={serverId} />
    </div>
  );
}

export function HostMcpServerPage({ serverId }: { serverId: string }) {
  return <McpServerSettings serverId={serverId} />;
}

export function HostMcpHubPage({ serverId }: { serverId: string }) {
  const host = useHostProfile(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return <McpHubSettings serverId={serverId} />;
}

export function HostChiefPage({ serverId }: { serverId: string }) {
  const host = useHostProfile(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <HostConnectionError serverId={serverId} />
      <DaemonConfigGate serverId={serverId} renderChildrenWhileLoading>
        <ChiefRoutingSection serverId={serverId} />
        <ChiefMemorySection serverId={serverId} />
      </DaemonConfigGate>
    </div>
  );
}

export function HostAgentProfilesPage({ serverId }: { serverId: string }) {
  const host = useHostProfile(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return <AgentProfilesPage key={serverId} serverId={serverId} />;
}

export function HostWorkspacesPage({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const host = useHostProfile(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <HostConnectionError serverId={serverId} />
      {isConnected ? (
        <DaemonConfigGate serverId={serverId}>
          <SettingsSection
            title={t("settings.hostSections.workspaces")}
            testID="host-page-workspaces-section"
          >
            <AutoArchiveMergedWorkspacesCard serverId={serverId} />
          </SettingsSection>
          <MetadataGenerationPage serverId={serverId} />
        </DaemonConfigGate>
      ) : (
        <ItemGroup className="items-center p-4">
          <span className="text-sm leading-[normal] text-muted-foreground">
            {t("settings.host.workspaces.unavailable")}
          </span>
        </ItemGroup>
      )}
    </div>
  );
}

interface HostProvidersPageProps {
  serverId: string;
  selectedProviderId?: string;
}

export function HostProvidersPage({ serverId, selectedProviderId }: HostProvidersPageProps) {
  const { t } = useTranslation();
  const host = useHostProfile(serverId);
  const compact = useIsCompactFormFactor();
  const refresh = useProviderListRefresh(serverId);
  const [addOpenForServer, setAddOpenForServer] = useState<string | null>(null);
  const addOpen = addOpenForServer === serverId;
  const openAdd = useCallback(() => setAddOpenForServer(serverId), [serverId]);
  const handleAddOpenChange = useCallback(
    (open: boolean) => setAddOpenForServer(open ? serverId : null),
    [serverId],
  );
  const openProvider = useCallback(
    (providerId: string) => openProviderSettings(serverId, providerId),
    [serverId],
  );
  const trailing = useMemo(
    () => (
      <div className="flex items-center gap-1.5">
        <ProviderRefreshButton refresh={refresh} form="icon" />
        <ProviderHeaderAddButton
          serverId={serverId}
          onPress={openAdd}
          iconOnly={Boolean(selectedProviderId)}
        />
      </div>
    ),
    [openAdd, refresh, selectedProviderId, serverId],
  );

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <HostConnectionError serverId={serverId} />
      <div data-testid="providers-section">
        <div className="mb-6 flex items-center justify-between gap-2">
          {!compact && (
            <h1
              data-testid="settings-detail-header-title"
              className="ml-1 min-w-0 truncate text-[26px] leading-8 font-medium tracking-tight"
            >
              {t("settings.hostSections.providers")}
            </h1>
          )}
          <div className="ml-auto">{trailing}</div>
        </div>
        <ProviderList
          serverId={serverId}
          selectedProviderId={selectedProviderId}
          onSelectProvider={openProvider}
          addOpen={addOpen}
          onAddOpenChange={handleAddOpenChange}
        />
      </div>
    </div>
  );
}

export function HostUsagePage({ serverId }: { serverId: string }) {
  const host = useHostProfile(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <HostConnectionError serverId={serverId} />
      <HostUsageSection serverId={serverId} hostLabel={host.label} />
    </div>
  );
}

export function HostTerminalsPage({ serverId }: { serverId: string }) {
  const host = useHostProfile(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <DaemonConfigGate serverId={serverId}>
        <DefaultShellSection serverId={serverId} />
      </DaemonConfigGate>
    </div>
  );
}

export function HostDaemonPage({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const host = useHostProfile(serverId);
  const daemonConnection = useHostRuntimeConnection(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <HostStatusBadges serverId={serverId} />
      <HostConnectionError serverId={serverId} />
      <SettingsSection>
        <DaemonUpdateCard
          serverId={serverId}
          connection={daemonConnection}
          isConnected={isConnected}
        />
      </SettingsSection>
      <DaemonConfigGate serverId={serverId}>
        <DaemonLifecycleSection serverId={serverId} />
        <SettingsSection title={t("settings.host.daemon.runtimeTitle")}>
          <SettingsCard key={serverId} testID="host-page-runtime-card">
            <RestartRecoverySection serverId={serverId} />
            <IdleRuntimeCleanupSection serverId={serverId} />
          </SettingsCard>
        </SettingsSection>
      </DaemonConfigGate>
      <SettingsSection title={t("settings.host.daemon.dangerZone")}>
        <RestartDaemonCard host={host} />
      </SettingsSection>
    </div>
  );
}

const delay = (ms: number) =>
  new Promise<void>((resolve) => {
    setTimeout(resolve, ms);
  });

function RestartDaemonCard({ host }: { host: HostProfile }) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const daemonConnection = useHostRuntimeConnection(host.serverId);
  const isConnected = useHostRuntimeIsConnected(host.serverId);
  const runtime = getHostRuntimeStore();
  const [isRestarting, setIsRestarting] = useState(false);
  const isMountedRef = useRef(true);

  useEffect(() => {
    return () => {
      isMountedRef.current = false;
    };
  }, []);

  const isHostConnected = useCallback(
    () => isHostRuntimeConnected(runtime.getSnapshot(host.serverId)),
    [host.serverId, runtime],
  );

  const waitForCondition = useCallback(
    async (predicate: () => boolean, timeoutMs: number, intervalMs = 250) => {
      const deadline = Date.now() + timeoutMs;
      while (Date.now() < deadline) {
        if (!isMountedRef.current) return false;
        if (predicate()) return true;
        await delay(intervalMs);
      }
      return predicate();
    },
    [],
  );

  const waitForDaemonRestart = useCallback(
    async (restartRequest: Promise<void>) => {
      const disconnectTimeoutMs = 30000;
      const reconnectTimeoutMs = 30000;
      const requestFailureDisconnectGraceMs = 2000;
      const disconnectedPromise = isHostConnected()
        ? waitForCondition(() => !isHostConnected(), disconnectTimeoutMs)
        : Promise.resolve(true);
      const restartResult = await restartRequest.then(
        () => ({ status: "accepted" as const }),
        async (error) => ({
          status: "rejected" as const,
          error,
          disconnectedAfterFailure: await waitForCondition(
            () => !isHostConnected(),
            requestFailureDisconnectGraceMs,
            100,
          ),
        }),
      );
      if (!isMountedRef.current) return;

      if (restartResult.status === "rejected" && !restartResult.disconnectedAfterFailure) {
        console.error(`[HostPage] Failed to restart daemon ${host.label}`, restartResult.error);
        setIsRestarting(false);
        showAlert(
          t("settings.host.daemon.restart.requestFailedTitle"),
          t("settings.host.daemon.restart.requestFailedMessage"),
        );
        return;
      }

      const disconnected =
        restartResult.status === "rejected"
          ? restartResult.disconnectedAfterFailure
          : await disconnectedPromise;
      const reconnected =
        disconnected && (await waitForCondition(() => isHostConnected(), reconnectTimeoutMs));
      if (isMountedRef.current) {
        setIsRestarting(false);
        if (!reconnected) {
          showAlert(
            t("settings.host.daemon.restart.unableToReconnectTitle"),
            t("settings.host.daemon.restart.unableToReconnectMessage", { name: host.label }),
          );
        }
      }
    },
    [host.label, isHostConnected, t, waitForCondition],
  );

  const handleRestart = useCallback(() => {
    if (!daemonConnection) {
      showAlert(
        t("settings.host.daemon.restart.unavailableTitle"),
        t("settings.host.daemon.restart.unavailableMessage"),
      );
      return;
    }
    if (!isHostConnected()) {
      showAlert(
        t("settings.host.daemon.restart.offlineTitle"),
        t("settings.host.daemon.restart.offlineMessage"),
      );
      return;
    }

    void confirmDialog({
      title: t("settings.host.daemon.restart.confirmTitle", { name: host.label }),
      message: t("settings.host.daemon.restart.confirmMessage"),
      confirmLabel: t("settings.host.daemon.restart.confirm"),
      cancelLabel: t("common.actions.cancel"),
      destructive: true,
    })
      .then((confirmed) => {
        if (!confirmed) return;
        setIsRestarting(true);
        const restartRequest = restartDaemonFromSettings(
          `settings_daemon_restart_${host.serverId}`,
          {
            restartServer: (reason) => daemonConnection.restartServer(reason),
          },
        );
        void waitForDaemonRestart(restartRequest);
        return;
      })
      .catch((error) => {
        console.error(`[HostPage] Failed to open restart confirmation for ${host.label}`, error);
        showAlert(
          t("settings.host.daemon.restart.requestFailedTitle"),
          t("settings.host.daemon.restart.dialogFailedMessage"),
        );
      });
  }, [daemonConnection, host.label, host.serverId, isHostConnected, t, waitForDaemonRestart]);

  const restartIcon = useMemo(
    () => <RotateCw size={theme.iconSize.sm} color={theme.colors.foreground} />,
    [theme.iconSize.sm, theme.colors.foreground],
  );

  return (
    <SettingsCard testID="host-page-restart-card">
      <SettingsRow
        label={t("settings.host.daemon.restart.title")}
        hint={t("settings.host.daemon.restart.hint")}
      >
        <Button
          variant="outline"
          size="sm"
          onClick={handleRestart}
          data-testid="host-page-restart-button"
          disabled={isRestarting || !daemonConnection || !isConnected}
        >
          {restartIcon}
          {isRestarting
            ? t("settings.host.daemon.restart.restarting")
            : t("settings.host.daemon.restart.confirm")}
        </Button>
      </SettingsRow>
    </SettingsCard>
  );
}

function AutoArchiveMergedWorkspacesCard({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const isConnected = useHostRuntimeIsConnected(serverId);
  const { config, patchConfig } = useDaemonConfig(serverId);
  const label = t("settings.host.workspaces.archiveAfterMerge.label");

  const handleValueChange = useCallback(
    (next: boolean) => {
      void patchConfig({ autoArchiveAfterMerge: next }).catch((error) => {
        console.error("[HostPage] Failed to update auto-archive after merge", error);
        showAlert(
          t("settings.host.workspaces.updateErrorTitle"),
          error instanceof Error ? error.message : String(error),
        );
      });
    },
    [patchConfig, t],
  );

  if (!isConnected) return null;

  return (
    <SettingsCard testID="host-page-auto-archive-merged-workspaces-card">
      <SettingsRow label={label} hint={t("settings.host.workspaces.archiveAfterMerge.description")}>
        <Switch
          checked={config?.autoArchiveAfterMerge === true}
          onCheckedChange={handleValueChange}
          aria-label={label}
          data-testid="host-page-auto-archive-merged-workspaces-switch"
        />
      </SettingsRow>
    </SettingsCard>
  );
}

function AppendSystemPromptCard({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const isConnected = useHostRuntimeIsConnected(serverId);
  const { config, patchConfig } = useDaemonConfig(serverId);
  const persistedPrompt = config?.appendSystemPrompt ?? "";
  const [draft, setDraft] = useState(persistedPrompt);
  const [isEditing, setIsEditing] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const header = useMemo<SheetHeader>(
    () => ({ title: t("settings.host.orchestration.systemPrompt.sheetTitle") }),
    [t],
  );

  useEffect(() => {
    setDraft(persistedPrompt);
  }, [persistedPrompt]);

  const hasChanges = draft !== persistedPrompt;

  const handleOpen = useCallback(() => {
    setDraft(persistedPrompt);
    setIsEditing(true);
  }, [persistedPrompt]);

  const handleClose = useCallback(() => {
    if (isSaving) return;
    setDraft(persistedPrompt);
    setIsEditing(false);
  }, [isSaving, persistedPrompt]);

  const handleSave = useCallback(() => {
    setIsSaving(true);
    void patchConfig({ appendSystemPrompt: draft })
      .then(() => {
        setIsEditing(false);
        return;
      })
      .catch((error) => {
        console.error("[HostPage] Failed to save append system prompt", error);
      })
      .finally(() => setIsSaving(false));
  }, [draft, patchConfig]);

  const handleReset = useCallback(() => {
    setDraft(persistedPrompt);
  }, [persistedPrompt]);

  if (!isConnected) return null;

  return (
    <>
      <SettingsCard testID="host-page-append-system-prompt-card">
        <SettingsRow
          label={t("settings.host.orchestration.systemPrompt.title")}
          hint={t("settings.host.orchestration.systemPrompt.hint")}
        >
          <Button
            variant="outline"
            size="sm"
            onClick={handleOpen}
            data-testid="host-page-append-system-prompt-edit"
          >
            {t("settings.host.orchestration.systemPrompt.edit")}
          </Button>
        </SettingsRow>
      </SettingsCard>

      {isEditing ? (
        <AdaptiveModalSheet
          header={header}
          visible
          onClose={handleClose}
          testID="host-page-append-system-prompt-sheet"
          desktopMaxWidth={560}
        >
          <SettingsTextArea
            testID="host-page-append-system-prompt-input"
            accessibilityLabel={t("settings.host.orchestration.systemPrompt.accessibilityLabel")}
            value={draft}
            onChangeText={setDraft}
            placeholder={t("settings.host.orchestration.systemPrompt.placeholder")}
          />
          <div className="flex flex-row justify-end gap-2">
            <Button
              variant="ghost"
              size="sm"
              onClick={handleReset}
              data-testid="host-page-append-system-prompt-reset"
              disabled={!hasChanges || isSaving}
            >
              {t("settings.host.orchestration.systemPrompt.reset")}
            </Button>
            <Button
              variant="default"
              size="sm"
              onClick={handleSave}
              data-testid="host-page-append-system-prompt-save"
              disabled={!hasChanges || isSaving}
            >
              {isSaving
                ? t("settings.host.orchestration.systemPrompt.saving")
                : t("settings.host.orchestration.systemPrompt.save")}
            </Button>
          </div>
        </AdaptiveModalSheet>
      ) : null}
    </>
  );
}
