// Port of archive/expo-app:packages/app/src/screens/settings/host-page.tsx: a host's Host, Connections and Agents pages; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/host-page.py; edit it directly.
import { ChevronRight, Globe, GripVertical, Monitor, RotateCw } from "lucide-react";
import type { TFunction } from "i18next";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { AgentProfilesPage } from "@/agent-profiles";
import { AgentSkillsSection } from "@/agent-skills";
import { ChiefMemorySection } from "@/settings/chief-memory-section";
import { ChiefRoutingSection } from "@/settings/chief-routing-section";
import { IdleRuntimeCleanupSection } from "@/settings/idle-runtime-cleanup-section";
import { McpHubSettings } from "@/mcp-hub/settings";
import { McpServerSettings } from "@/mcp-server/settings-page";
import { ProviderList, ProviderRefreshButton, useProviderListRefresh } from "@/provider-settings";
import { openProviderSettings } from "@/navigation/settings-navigation";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import { SettingsTextArea } from "@/widgets/settings-textarea";
import { Button } from "@/ui/button";
import { Badge } from "@/ui/badge";
import { Switch } from "@/ui/switch";
import { DefaultShellSection } from "@/settings/default-shell-section";
import { PairDeviceModal } from "@/settings/pair-device-modal";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { NetworkSection } from "@/settings/network-section";
import { DevicesAccessSection } from "@/devices/devices-access-section";
import { PairDeviceHeaderAction } from "@/devices/pair-device-header-action";
import { canManageAccess, canManageDaemon } from "@/devices/access-model";
import { ConnectedClientsSection } from "@/devices/connected-clients-section";
import { ConnectedHostsSection } from "@/devices/connected-hosts-section";
import { TailscaleSection } from "@/devices/ways-to-connect";
import { DaemonUpdateCard } from "@/settings/daemon-update-card";
import { DaemonConfigGate } from "@/settings/daemon-config-gate";
import { resolveHostRefusal } from "@/hosts/host-refusal";
import { classifyConnectionFailure, type ConnectionFailure } from "@/hosts/connection-failure";
import { ConnectionFailureDetails } from "@/hosts/connection-failure-details";
import { HostRefusalAlert } from "@/hosts/host-refusal-alert";
import { useActiveRefusalHost } from "@/hosts/host-refusal-sheet-state";
import { useIsFocused } from "@/platform/route-focus";
import { DaemonLifecycleSection } from "@/settings/daemon-lifecycle-section";
import { MetadataGenerationPage } from "@/settings/metadata-generation-page";
import {
  orderConnectionsByPriority,
  type ConnectionProbeState,
} from "@/runtime/connection-selection";
import {
  getHostRuntimeStore,
  isHostRuntimeConnected,
  type HostRuntimeSnapshot,
  useHostMutations,
  useHostRuntimeConnection,
  useHostRuntimeIsConnected,
  useHostRuntimeSnapshot,
  useHosts,
} from "@/runtime/host-runtime";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useSessionStore } from "@/stores/session-store";
import type { HostConnection, HostProfile } from "@/types/host-connection";
import { confirmDialog } from "@/utils/confirm-dialog";
import { formatConnectionStatus, getConnectionStatusTone } from "@/utils/daemons";
import { formatLatency } from "@/lib/latency";
import type { Theme } from "@/styles/theme";
import { restartDaemonFromSettings } from "@/settings/daemon-restart";
import { useThemeObject } from "@/app/theme-object";
import { showAlert } from "@/platform/alert";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";

function formatHostConnectionLabel(connection: HostConnection, t: TFunction): string {
  if (connection.type === "relay") {
    return `${t("settings.host.badges.relay")} (${connection.relayEndpoint})`;
  }
  if (connection.type === "directSocket") {
    return `Unix (${connection.path})`;
  }
  if (connection.type === "directPipe") {
    return `Pipe (${connection.path})`;
  }
  if (connection.type === "remoteSsh") {
    return `SSH (${connection.host})`;
  }
  if (connection.type === "routed") {
    return `Routed (${connection.originServerId})`;
  }
  return `TCP (${connection.endpoint})`;
}

function formatActiveConnectionBadge(
  activeConnection: { type: HostConnection["type"]; display: string } | null,
  theme: Theme,
  t: TFunction,
): { icon: React.ReactNode; text: string } | null {
  if (!activeConnection) return null;
  if (activeConnection.type === "relay") {
    return {
      icon: <Globe size={theme.iconSize.sm} color={theme.colors.foregroundMuted} />,
      text: t("settings.host.badges.relay"),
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
  const daemonVersion = useSessionStore(
    (state) => state.sessions[serverId]?.serverInfo?.version ?? null,
  );

  const connectionStatus = snapshot?.connectionStatus ?? "connecting";
  const activeConnection = snapshot?.activeConnection ?? null;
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
  const connectionBadge = formatActiveConnectionBadge(activeConnection, theme, t);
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

// eslint-disable-next-line complexity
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
  const unsupportedOnly = isUnsupportedRemoteSshHost(host);
  if (unsupportedOnly) {
    return (
      <div
        className="mb-2 text-sm leading-[normal] text-muted-foreground"
        data-testid="host-connection-unsupported"
      >
        {t("settings.host.connections.remoteSshUnsupported")}
      </div>
    );
  }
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
  const lastError = snapshot?.lastError ?? null;
  const connectionError =
    typeof lastError === "string" && lastError.trim().length > 0 ? lastError.trim() : null;
  if (!connectionError && !snapshot?.lastFailure) return null;
  const failure =
    snapshot?.lastFailure ??
    classifyConnectionFailure(
      { message: connectionError ?? "" },
      {
        connectionType: snapshot?.activeConnection?.type ?? null,
        helloRejection: snapshot?.helloRejection ?? null,
      },
    );
  return (
    <div className="mb-2" data-testid="host-connection-error">
      <ConnectionFailureDetails
        failure={failure}
        raw={connectionError}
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
      <HostDevicesBody serverId={serverId} />
    </div>
  );
}

function HostDevicesBody({ serverId }: { serverId: string }) {
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const accountsSupported = serverInfo?.features?.daemonAccounts === true;

  if (accountsSupported) {
    const canManage = canManageAccess(serverInfo?.permissions);
    const canManageHost = canManageDaemon(serverInfo?.permissions);
    if (!canManage) {
      return (
        <>
          <DevicesAccessSection serverId={serverId} />
          {canManageHost ? <TailscaleSection serverId={serverId} /> : null}
        </>
      );
    }
    return (
      <>
        <PairDeviceHeaderAction serverId={serverId} />
        <DevicesAccessSection serverId={serverId} />
        <ConnectedHostsSection serverId={serverId} />
        <TailscaleSection serverId={serverId} />
        <PairDeviceRow serverId={serverId} />
        <DaemonConfigGate serverId={serverId}>
          <NetworkSection serverId={serverId} />
        </DaemonConfigGate>
      </>
    );
  }

  return (
    <>
      <PairDeviceHeaderAction serverId={serverId} />
      <DevicesAccessSection serverId={serverId} />
      <ConnectedClientsSection serverId={serverId} />
      <ConnectedHostsSection serverId={serverId} />
      <TailscaleSection serverId={serverId} />
      <DaemonConfigGate serverId={serverId}>
        <NetworkSection serverId={serverId} />
      </DaemonConfigGate>
    </>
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
          <IdleRuntimeCleanupSection serverId={serverId} />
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

  return (
    <DaemonConfigGate serverId={serverId}>
      <AgentProfilesPage key={serverId} serverId={serverId} />
    </DaemonConfigGate>
  );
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

export function HostProvidersPage({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const host = useHostProfile(serverId);
  const refresh = useProviderListRefresh(serverId);
  const openProvider = useCallback(
    (providerId: string) => openProviderSettings(serverId, providerId),
    [serverId],
  );
  const trailing = useMemo(
    () => <ProviderRefreshButton refresh={refresh} form="icon" />,
    [refresh],
  );

  if (!host) {
    return <HostNotFound />;
  }

  return (
    <div className="flex flex-col">
      <HostConnectionError serverId={serverId} />
      <SettingsSection
        title={t("settings.providers.title")}
        trailing={trailing}
        testID="providers-section"
      >
        <ProviderList serverId={serverId} onSelectProvider={openProvider} />
      </SettingsSection>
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
      <DaemonUpdateCard
        serverId={serverId}
        connection={daemonConnection}
        isConnected={isConnected}
      />
      <DaemonConfigGate serverId={serverId}>
        <DaemonLifecycleSection serverId={serverId} />
      </DaemonConfigGate>
      <SettingsSection title={t("settings.host.daemon.dangerZone")}>
        <RestartDaemonCard host={host} />
      </SettingsSection>
    </div>
  );
}

function getConnectionId(connection: HostConnection): string {
  return connection.id;
}

export function ConnectionsSection({ host }: { host: HostProfile }) {
  const { t } = useTranslation();
  const { removeConnection, reorderConnections } = useHostMutations();
  const snapshot = useHostRuntimeSnapshot(host.serverId);
  const probeByConnectionId = snapshot?.probeByConnectionId;
  const orderedConnections = useMemo(() => orderConnectionsByPriority(host), [host]);
  const [pendingRemoveConnection, setPendingRemoveConnection] = useState<{
    connectionId: string;
    title: string;
  } | null>(null);
  const [isRemovingConnection, setIsRemovingConnection] = useState(false);
  const removeConnectionHeader = useMemo<SheetHeader>(
    () => ({ title: t("settings.host.connections.removeTitle") }),
    [t],
  );

  const handleRequestRemove = useCallback(
    (connection: HostConnection) => {
      setPendingRemoveConnection({
        connectionId: connection.id,
        title: formatHostConnectionLabel(connection, t),
      });
    },
    [t],
  );

  const handleCloseConfirm = useCallback(() => {
    if (isRemovingConnection) return;
    setPendingRemoveConnection(null);
  }, [isRemovingConnection]);

  const handleCancelConfirm = useCallback(() => {
    setPendingRemoveConnection(null);
  }, []);

  const handleReorder = useCallback(
    (connections: HostConnection[]) => {
      const connectionIds = connections.map((connection) => connection.id);
      void reorderConnections(host.serverId, connectionIds).catch((error) => {
        console.error("[HostPage] Failed to reorder connections", error);
        showAlert(
          t("settings.host.connections.removeErrorTitle"),
          t("settings.host.connections.reorderErrorMessage"),
        );
      });
    },
    [host.serverId, reorderConnections, t],
  );

  const handleRetryConnection = useCallback(() => {
    void getHostRuntimeStore().runProbeCycleNow(host.serverId);
  }, [host.serverId]);

  const renderConnection = useCallback(
    (conn: HostConnection, sortable: SortableItemProps) => {
      const probe = probeByConnectionId?.get(conn.id);
      return (
        <ConnectionRow
          connection={conn}
          sortable={sortable}
          dragDisabled={orderedConnections.length === 1}
          probe={probe}
          helloRejection={snapshot?.helloRejection ?? null}
          onRemove={handleRequestRemove}
          onRetry={handleRetryConnection}
        />
      );
    },
    [
      handleRequestRemove,
      handleRetryConnection,
      orderedConnections.length,
      probeByConnectionId,
      snapshot?.helloRejection,
    ],
  );

  const handleConfirmRemove = useCallback(() => {
    if (!pendingRemoveConnection) return;
    const { connectionId } = pendingRemoveConnection;
    setIsRemovingConnection(true);
    void removeConnection(host.serverId, connectionId)
      .then(() => setPendingRemoveConnection(null))
      .catch((error) => {
        console.error("[HostPage] Failed to remove connection", error);
        showAlert(
          t("settings.host.connections.removeErrorTitle"),
          t("settings.host.connections.removeErrorMessage"),
        );
      })
      .finally(() => setIsRemovingConnection(false));
  }, [pendingRemoveConnection, removeConnection, host.serverId, t]);

  return (
    <SettingsSection title={t("settings.host.connections.title")}>
      <ItemGroup data-testid="host-page-connections-card">
        <SortableList
          items={orderedConnections}
          getId={getConnectionId}
          onReorder={handleReorder}
          render={renderConnection}
        />
      </ItemGroup>

      {pendingRemoveConnection ? (
        <AdaptiveModalSheet
          header={removeConnectionHeader}
          visible
          onClose={handleCloseConfirm}
          testID="remove-connection-confirm-modal"
        >
          <span className="block text-sm leading-[normal] text-muted-foreground">
            {t("settings.host.connections.removeMessage", {
              name: pendingRemoveConnection.title,
            })}
          </span>
          <div className="mt-4 flex flex-row items-center justify-end gap-2">
            <Button
              variant="secondary"
              size="sm"
              onClick={handleCancelConfirm}
              disabled={isRemovingConnection}
            >
              {t("common.actions.cancel")}
            </Button>
            <Button
              variant="destructive"
              size="sm"
              onClick={handleConfirmRemove}
              data-testid="remove-connection-confirm"
              disabled={isRemovingConnection}
            >
              {t("settings.host.connections.removeAction")}
            </Button>
          </div>
        </AdaptiveModalSheet>
      ) : null}
    </SettingsSection>
  );
}

function resolveConnectionRowFailureInfo(
  connection: HostConnection,
  probe: ConnectionProbeState | undefined,
  helloRejection: HostRuntimeSnapshot["helloRejection"],
): ConnectionFailure | null {
  if (probe?.status !== "unavailable") return null;
  if (probe.failureInfo) return probe.failureInfo;
  if (!probe.failure) return null;
  return classifyConnectionFailure(
    { message: probe.failure },
    { connectionType: connection.type, helloRejection },
  );
}

function isUnsupportedHostConnection(connection: HostConnection): boolean {
  return connection.type === "remoteSsh";
}

function resolveConnectionRowLatencyText(input: {
  connection: HostConnection;
  probe: ConnectionProbeState | undefined;
  helloRejection: HostRuntimeSnapshot["helloRejection"];
  failureInfo: ConnectionFailure | null;
  t: TFunction;
}): string {
  const { connection, probe, helloRejection, failureInfo, t } = input;
  if (isUnsupportedHostConnection(connection)) {
    return t("settings.host.connections.unsupported");
  }
  switch (probe?.status) {
    case "standby":
      return t("settings.host.connections.standby");
    case "unavailable": {
      if (helloRejection) {
        return resolveHostRefusal({ rejection: helloRejection, hostName: "", t }).shortStatus;
      }
      if (failureInfo) {
        return t(`connectionFailure.kinds.${failureInfo.kind}`);
      }
      if (probe.failure) return probe.failure;
      return t("settings.host.connections.unavailable");
    }
    case "available":
      return formatLatency(probe.latencyMs);
    default:
      return "...";
  }
}

function ConnectionRow({
  connection,
  sortable,
  dragDisabled,
  probe,
  helloRejection,
  onRemove,
  onRetry,
}: {
  connection: HostConnection;
  sortable: SortableItemProps;
  dragDisabled: boolean;
  probe: ConnectionProbeState | undefined;
  helloRejection: HostRuntimeSnapshot["helloRejection"];
  onRemove: (connection: HostConnection) => void;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const title = formatHostConnectionLabel(connection, t);
  const unsupported = isUnsupportedHostConnection(connection);

  const failureInfo = resolveConnectionRowFailureInfo(connection, probe, helloRejection);
  const latencyText = resolveConnectionRowLatencyText({
    connection,
    probe,
    helloRejection,
    failureInfo,
    t,
  });
  const latencyColor =
    !unsupported && probe?.status === "unavailable"
      ? theme.colors.palette.red[300]
      : theme.colors.foregroundMuted;

  const handlePressRemove = useCallback(() => {
    onRemove(connection);
  }, [onRemove, connection]);

  const latencyTextStyle = useMemo(() => ({ color: latencyColor }), [latencyColor]);

  return (
    <Item
      ref={sortable.nodeRef}
      variant="outline"
      className={sortable.isDragging ? "bg-background" : undefined}
      style={sortable.style}
      data-testid={`host-connection-${connection.id}`}
    >
      <Button
        ref={sortable.handle.ref}
        variant="ghost"
        size="icon-sm"
        className="cursor-grab touch-none active:cursor-grabbing"
        disabled={dragDisabled}
        aria-label={t("settings.host.connections.dragHandle", { name: title })}
        {...sortable.handle.attributes}
        {...sortable.handle.listeners}
      >
        <GripVertical aria-hidden="true" />
      </Button>
      <ItemContent>
        <ItemTitle className="truncate">{title}</ItemTitle>
        {unsupported ? (
          <span
            className="text-sm leading-[normal] text-muted-foreground"
            data-testid={`host-connection-unsupported-${connection.id}`}
          >
            {t("settings.host.connections.remoteSshUnsupported")}
          </span>
        ) : null}
        {!unsupported && probe?.status === "unavailable" && (failureInfo || probe.failure) ? (
          <ConnectionFailureDetails
            failure={failureInfo}
            raw={probe.failure ?? null}
            compact
            hideSummary
            testID={`host-connection-failure-${connection.id}`}
            onRetry={onRetry}
          />
        ) : null}
      </ItemContent>
      <span className="mr-2 text-sm leading-[normal]" style={latencyTextStyle}>
        {latencyText}
      </span>
      <Button variant="ghost" size="sm" className="text-destructive" onClick={handlePressRemove}>
        {t("settings.host.connections.removeAction")}
      </Button>
    </Item>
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
    <ItemGroup data-testid="host-page-restart-card">
      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.daemon.restart.title")}</ItemTitle>
          <ItemDescription>{t("settings.host.daemon.restart.hint")}</ItemDescription>
        </ItemContent>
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
      </Item>
    </ItemGroup>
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
    <ItemGroup data-testid="host-page-auto-archive-merged-workspaces-card">
      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{label}</ItemTitle>
          <ItemDescription>
            {t("settings.host.workspaces.archiveAfterMerge.description")}
          </ItemDescription>
        </ItemContent>
        <Switch
          checked={config?.autoArchiveAfterMerge === true}
          onCheckedChange={handleValueChange}
          aria-label={label}
          data-testid="host-page-auto-archive-merged-workspaces-switch"
        />
      </Item>
    </ItemGroup>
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
      <ItemGroup data-testid="host-page-append-system-prompt-card">
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.orchestration.systemPrompt.title")}</ItemTitle>
            <ItemDescription>{t("settings.host.orchestration.systemPrompt.hint")}</ItemDescription>
          </ItemContent>
          <Button
            variant="outline"
            size="sm"
            onClick={handleOpen}
            data-testid="host-page-append-system-prompt-edit"
          >
            {t("settings.host.orchestration.systemPrompt.edit")}
          </Button>
        </Item>
      </ItemGroup>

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

function PairDeviceRow({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const [isModalOpen, setIsModalOpen] = useState(false);

  const handleOpen = useCallback(() => setIsModalOpen(true), []);
  const handleClose = useCallback(() => setIsModalOpen(false), []);

  return (
    <ItemGroup>
      <Item asChild variant="outline" className="w-full text-left">
        <button type="button" onClick={handleOpen} data-testid="host-page-pair-device-row">
          <ItemContent>
            <ItemTitle>{t("settings.host.pairDevices.rowTitle")}</ItemTitle>
            <ItemDescription>{t("settings.host.pairDevices.rowHint")}</ItemDescription>
          </ItemContent>
          <ChevronRight size={theme.iconSize.sm} color={theme.colors.foregroundMuted} />
        </button>
      </Item>

      <PairDeviceModal
        serverId={serverId}
        visible={isModalOpen}
        onClose={handleClose}
        testID="host-page-pair-device-card"
      />
    </ItemGroup>
  );
}
