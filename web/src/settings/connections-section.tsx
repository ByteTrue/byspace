import { GripVertical } from "lucide-react";
import type { TFunction } from "i18next";
import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import { Button } from "@/ui/button";
import { Badge } from "@/ui/badge";
import { SettingsAddRow } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { Item, ItemContent, ItemGroup, ItemTitle } from "@/ui/item";
import { resolveHostRefusal } from "@/hosts/host-refusal";
import { classifyConnectionFailure, type ConnectionFailure } from "@/hosts/connection-failure";
import { ConnectionFailureDetails } from "@/hosts/connection-failure-details";
import { AddHostModal } from "@/hosts/add-host-modal";
import {
  orderConnectionsByPriority,
  type ConnectionProbeState,
} from "@/runtime/connection-selection";
import {
  getHostRuntimeStore,
  useHostMutations,
  useHostRuntimeSnapshot,
  type HostRuntimeSnapshot,
} from "@/runtime/host-runtime";
import type { HostConnection, HostProfile } from "@/types/host-connection";
import { formatLatency } from "@/lib/latency";
import { useThemeObject } from "@/app/theme-object";
import { showAlert } from "@/platform/alert";

function formatHostConnectionLabel(
  connection: HostConnection,
  t: TFunction,
  originLabel?: string | null,
): string {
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
    return `Routed (${originLabel?.trim() || connection.originServerId})`;
  }
  return `TCP (${connection.endpoint})`;
}

function getConnectionId(connection: HostConnection): string {
  return connection.id;
}

export function ConnectionsSection({
  host,
  originLabelFor,
}: {
  host: HostProfile;
  originLabelFor?: (serverId: string) => string | null | undefined;
}) {
  const { t } = useTranslation();
  const { removeConnection, reorderConnections } = useHostMutations();
  const snapshot = useHostRuntimeSnapshot(host.serverId);
  const probeByConnectionId = snapshot?.probeByConnectionId;
  const activeConnectionId = snapshot?.activeConnectionId ?? null;
  const orderedConnections = useMemo(() => orderConnectionsByPriority(host), [host]);
  const [pendingRemoveConnection, setPendingRemoveConnection] = useState<{
    connectionId: string;
    title: string;
  } | null>(null);
  const [isAddConnectionVisible, setIsAddConnectionVisible] = useState(false);
  const [isRemovingConnection, setIsRemovingConnection] = useState(false);
  const openAddConnection = useCallback(() => setIsAddConnectionVisible(true), []);
  const closeAddConnection = useCallback(() => setIsAddConnectionVisible(false), []);
  const connectionTitle = useCallback(
    (connection: HostConnection) =>
      formatHostConnectionLabel(
        connection,
        t,
        connection.type === "routed" ? originLabelFor?.(connection.originServerId) : null,
      ),
    [originLabelFor, t],
  );
  const removeConnectionHeader = useMemo<SheetHeader>(
    () => ({ title: t("settings.host.connections.removeTitle") }),
    [t],
  );

  const handleRequestRemove = useCallback(
    (connection: HostConnection) => {
      setPendingRemoveConnection({
        connectionId: connection.id,
        title: connectionTitle(connection),
      });
    },
    [connectionTitle],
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
          title={connectionTitle(conn)}
          isActive={activeConnectionId === conn.id}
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
      activeConnectionId,
      connectionTitle,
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
    <SettingsSection
      title={t("settings.host.connections.title")}
      description={t("settings.deviceHosts.routes.description", { name: host.label })}
    >
      <ItemGroup data-testid="host-page-connections-card">
        <SortableList
          items={orderedConnections}
          getId={getConnectionId}
          onReorder={handleReorder}
          render={renderConnection}
        />
        <SettingsAddRow
          label={t("settings.deviceHosts.routes.addConnection")}
          onPress={openAddConnection}
          testID="host-page-add-connection"
        />
      </ItemGroup>
      {isAddConnectionVisible ? <AddHostModal visible onClose={closeAddConnection} /> : null}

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

function isUnsupportedHostConnection(connection: HostConnection): boolean {
  return connection.type === "remoteSsh";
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
  title,
  isActive,
  sortable,
  dragDisabled,
  probe,
  helloRejection,
  onRemove,
  onRetry,
}: {
  connection: HostConnection;
  title: string;
  isActive: boolean;
  sortable: SortableItemProps;
  dragDisabled: boolean;
  probe: ConnectionProbeState | undefined;
  helloRejection: HostRuntimeSnapshot["helloRejection"];
  onRemove: (connection: HostConnection) => void;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  const theme = useThemeObject();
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
        <div className="flex min-w-0 flex-row items-center gap-2">
          <ItemTitle className="truncate">{title}</ItemTitle>
          {isActive ? (
            <Badge variant="secondary" data-testid={`host-route-active-${connection.id}`}>
              {t("settings.host.connections.active")}
            </Badge>
          ) : null}
        </div>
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
