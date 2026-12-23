import { Activity, GripVertical, Pin, PinOff } from "lucide-react";
import type { TFunction } from "i18next";
import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { AdaptiveModalSheet, type SheetHeader } from "@/widgets/adaptive-modal-sheet";
import { SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import { Button } from "@/ui/button";
import { Badge } from "@/ui/badge";
import { SettingsAddRow } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Spinner } from "@/ui/spinner";
import { resolveHostRefusal } from "@/hosts/host-refusal";
import { classifyConnectionFailure, type ConnectionFailure } from "@/hosts/connection-failure";
import { ConnectionFailureDetails } from "@/hosts/connection-failure-details";
import { AddHostModal } from "@/hosts/add-host-modal";
import { useFetchQuery } from "@/data/query";
import { daemonPairingOfferQueryKey } from "@/data/daemon-pairing";
import { canManageAccess } from "@/devices/access-model";
import { normalizeRelayEndpointAddress } from "@/protocol/relay-endpoints";
import type { DaemonPairingOffer } from "@/protocol/messages";
import { toErrorMessage } from "@/lib/error-messages";
import { useSessionStore } from "@/stores/session-store";
import { formatConnectionEndpoint } from "@/hosts/connection-display";
import { probeLatencyMs, type ConnectionProbeState } from "@/runtime/connection-selection";
import {
  getHostRuntimeStore,
  useHostMutations,
  useHostRuntimeConnection,
  useHostRuntimeSnapshot,
  type HostRuntimeSnapshot,
  type HostMutations,
} from "@/runtime/host-runtime";
import type { HostConnection, HostProfile } from "@/types/host-connection";
import { formatLatency } from "@/lib/latency";
import { showAlert } from "@/platform/alert";

function formatHostConnectionLabel(
  connection: HostConnection,
  t: TFunction,
  originLabel?: string | null,
): string {
  if (connection.type === "relay") {
    const label =
      connection.label?.trim() ||
      formatConnectionEndpoint(connection.relayEndpoint) ||
      connection.relayEndpoint;
    return `${t("settings.host.badges.relay")} (${label})`;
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

async function setHostPinnedConnection(
  mutations: HostMutations,
  serverId: string,
  connectionId: string | null,
): Promise<void> {
  if (typeof mutations.setPinnedConnection === "function") {
    await mutations.setPinnedConnection(serverId, connectionId);
    return;
  }
  if (connectionId === null && typeof mutations.unpinConnection === "function") {
    await mutations.unpinConnection(serverId);
    return;
  }
  await mutations.pinConnection(serverId, connectionId);
}

function normalizeRelayEndpointKey(address: string, useTls: boolean): string {
  try {
    return normalizeRelayEndpointAddress(address, useTls).address;
  } catch {
    return address.trim().toLowerCase();
  }
}

function useAvailableRelayOffers(host: HostProfile, isOnline: boolean): DaemonPairingOffer[] {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(host.serverId);
  const serverInfo = useSessionStore((state) => state.sessions[host.serverId]?.serverInfo ?? null);
  const canViewPairing = canManageAccess(serverInfo?.permissions);
  const pairingQuery = useFetchQuery({
    queryKey: daemonPairingOfferQueryKey(host.serverId),
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonPairingOffer();
    },
    enabled: Boolean(connection && isOnline && canViewPairing),
    dataShape: "value",
    staleTimeMs: 0,
    retry: 1,
  });
  if (!canViewPairing) return [];
  return pairingQuery.data?.offers ?? [];
}

export function ConnectionsSection({
  host,
  originLabelFor,
}: {
  host: HostProfile;
  originLabelFor?: (serverId: string) => string | null | undefined;
}) {
  const { t } = useTranslation();
  const hostMutations = useHostMutations();
  const { removeConnection, reorderConnections, upsertConnectionFromOfferUrl } = hostMutations;
  const snapshot = useHostRuntimeSnapshot(host.serverId);
  const probeByConnectionId = snapshot?.probeByConnectionId;
  const activeConnectionId = snapshot?.activeConnectionId ?? null;
  const orderedConnections = host.connections;
  const isOnline = snapshot?.connectionStatus === "online";
  const availableRelayOffers = useAvailableRelayOffers(host, isOnline);
  const [addedRelayEndpoints, setAddedRelayEndpoints] = useState<Set<string>>(() => new Set());
  const [addingRelayEndpointId, setAddingRelayEndpointId] = useState<string | null>(null);
  const [addRelayEndpointError, setAddRelayEndpointError] = useState<string | null>(null);
  const savedRelayEndpoints = useMemo(() => {
    const endpoints = new Set<string>();
    for (const connection of host.connections) {
      if (connection.type !== "relay") continue;
      endpoints.add(
        normalizeRelayEndpointKey(connection.relayEndpoint, connection.useTls ?? false),
      );
    }
    return endpoints;
  }, [host.connections]);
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

  const handleTestConnections = useCallback(() => {
    void getHostRuntimeStore()
      .testRoutes(host.serverId)
      .catch((error) => {
        console.error("[HostPage] Failed to test connections", error);
        showAlert(
          t("settings.host.connections.testErrorTitle"),
          t("settings.host.connections.testErrorMessage"),
        );
      });
  }, [host.serverId, t]);

  const handleTogglePin = useCallback(
    (connection: HostConnection) => {
      const nextPinnedConnectionId =
        host.pinnedConnectionId === connection.id ? null : connection.id;
      void setHostPinnedConnection(hostMutations, host.serverId, nextPinnedConnectionId).catch(
        (error) => {
          console.error("[HostPage] Failed to pin connection", error);
          showAlert(
            t("settings.host.connections.pinErrorTitle"),
            t("settings.host.connections.pinErrorMessage"),
          );
        },
      );
    },
    [host.pinnedConnectionId, host.serverId, hostMutations, t],
  );

  const renderConnection = useCallback(
    (conn: HostConnection, sortable: SortableItemProps) => {
      const probe = probeByConnectionId?.get(conn.id);
      return (
        <ConnectionRow
          connection={conn}
          title={connectionTitle(conn)}
          isActive={activeConnectionId === conn.id}
          isPinned={host.pinnedConnectionId === conn.id}
          sortable={sortable}
          dragDisabled={orderedConnections.length === 1}
          probe={probe}
          helloRejection={snapshot?.helloRejection ?? null}
          onTogglePin={handleTogglePin}
          onRemove={handleRequestRemove}
          onTest={handleTestConnections}
        />
      );
    },
    [
      activeConnectionId,
      connectionTitle,
      handleRequestRemove,
      handleTestConnections,
      handleTogglePin,
      host.pinnedConnectionId,
      orderedConnections.length,
      probeByConnectionId,
      snapshot?.helloRejection,
    ],
  );

  const handleAddRelayEndpoint = useCallback(
    (offer: DaemonPairingOffer) => {
      if (addingRelayEndpointId !== null) return;
      setAddingRelayEndpointId(offer.endpointId);
      setAddRelayEndpointError(null);
      void upsertConnectionFromOfferUrl(offer.url)
        .then(() => {
          setAddedRelayEndpoints((current) => new Set(current).add(offer.endpointId));
          return undefined;
        })
        .catch((error) => {
          console.error("[HostPage] Failed to add relay route", error);
          setAddRelayEndpointError(
            t("settings.host.connections.addRelayRouteError", { message: toErrorMessage(error) }),
          );
        })
        .finally(() => setAddingRelayEndpointId(null));
    },
    [addingRelayEndpointId, t, upsertConnectionFromOfferUrl],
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

  const pinnedConnection =
    host.pinnedConnectionId === null
      ? null
      : (host.connections.find((connection) => connection.id === host.pinnedConnectionId) ?? null);
  const selectionModeText = pinnedConnection
    ? t("settings.host.connections.selectionPinned", {
        name: connectionTitle(pinnedConnection),
      })
    : t("settings.host.connections.selectionAutomatic");
  const selectionModeBadge = useMemo(
    () => (
      <Badge variant="outline" data-testid="host-connections-selection-mode">
        {selectionModeText}
      </Badge>
    ),
    [selectionModeText],
  );

  return (
    <>
      <SettingsSection
        title={t("settings.host.connections.title")}
        description={t("settings.deviceHosts.routes.description", { name: host.label })}
        trailing={selectionModeBadge}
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

      {isOnline && availableRelayOffers.length > 0 ? (
        <SettingsSection
          title={t("settings.host.connections.relayEndpoints.title")}
          info={t("settings.host.connections.relayEndpoints.info")}
          testID="host-relay-endpoints-section"
        >
          {addRelayEndpointError ? (
            <span
              role="alert"
              className="mb-2 block text-sm leading-[normal] text-destructive"
              data-testid="host-relay-endpoint-add-error"
            >
              {addRelayEndpointError}
            </span>
          ) : null}
          <ItemGroup data-testid="host-relay-endpoints-card">
            {availableRelayOffers.map((offer) => (
              <RelayEndpointRow
                key={offer.endpointId}
                offer={offer}
                isSaved={
                  savedRelayEndpoints.has(normalizeRelayEndpointKey(offer.address, offer.useTls)) ||
                  addedRelayEndpoints.has(offer.endpointId)
                }
                isAdding={addingRelayEndpointId === offer.endpointId}
                disabled={addingRelayEndpointId !== null}
                onAdd={handleAddRelayEndpoint}
              />
            ))}
          </ItemGroup>
        </SettingsSection>
      ) : null}
    </>
  );
}

function RelayEndpointRow({
  offer,
  isSaved,
  isAdding,
  disabled,
  onAdd,
}: {
  offer: DaemonPairingOffer;
  isSaved: boolean;
  isAdding: boolean;
  disabled: boolean;
  onAdd: (offer: DaemonPairingOffer) => void;
}) {
  const { t } = useTranslation();
  const handleAdd = useCallback(() => onAdd(offer), [offer, onAdd]);
  let actionLabel = t("settings.host.connections.relayEndpoints.addRoute");
  if (isSaved) {
    actionLabel = t("settings.host.connections.relayEndpoints.added");
  } else if (isAdding) {
    actionLabel = t("settings.host.connections.relayEndpoints.adding");
  }
  return (
    <Item variant="outline" data-testid={`host-relay-endpoint-${offer.endpointId}`}>
      <ItemContent>
        <ItemTitle>{offer.label}</ItemTitle>
        <ItemDescription>{offer.address}</ItemDescription>
      </ItemContent>
      <Button
        variant="outline"
        size="sm"
        disabled={isSaved || disabled}
        onClick={handleAdd}
        data-testid={`host-relay-endpoint-add-${offer.endpointId}`}
      >
        {isAdding ? <Spinner data-icon="inline-start" /> : null}
        {actionLabel}
      </Button>
    </Item>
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

function resolveConnectionRowStatusText(input: {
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
    case "pending":
      return t("settings.host.connections.testing");
    case "unavailable": {
      if (helloRejection) {
        return resolveHostRefusal({ rejection: helloRejection, hostName: "", t }).shortStatus;
      }
      if (failureInfo) return t(`connectionFailure.kinds.${failureInfo.kind}`);
      if (probe.failure) return probe.failure;
      return t("settings.host.connections.unavailable");
    }
    case "available":
      return t("settings.host.connections.available");
    default:
      return t("settings.host.connections.notTested");
  }
}

function ConnectionPinButton({
  connectionId,
  isPinned,
  onToggle,
}: {
  connectionId: string;
  isPinned: boolean;
  onToggle: () => void;
}) {
  const { t } = useTranslation();
  return (
    <Button
      variant="outline"
      size="sm"
      onClick={onToggle}
      aria-pressed={isPinned}
      data-testid={`host-route-pin-${connectionId}`}
    >
      {isPinned ? <PinOff aria-hidden="true" /> : <Pin aria-hidden="true" />}
      {isPinned
        ? t("settings.host.connections.unpinAction")
        : t("settings.host.connections.pinAction")}
    </Button>
  );
}

function ConnectionRow({
  connection,
  title,
  isActive,
  isPinned,
  sortable,
  dragDisabled,
  probe,
  helloRejection,
  onTogglePin,
  onRemove,
  onTest,
}: {
  connection: HostConnection;
  title: string;
  isActive: boolean;
  isPinned: boolean;
  sortable: SortableItemProps;
  dragDisabled: boolean;
  probe: ConnectionProbeState | undefined;
  helloRejection: HostRuntimeSnapshot["helloRejection"];
  onTogglePin: (connection: HostConnection) => void;
  onRemove: (connection: HostConnection) => void;
  onTest: () => void;
}) {
  const { t } = useTranslation();
  const unsupported = isUnsupportedHostConnection(connection);
  const isTesting = probe?.status === "pending";
  const failureInfo = resolveConnectionRowFailureInfo(connection, probe, helloRejection);
  const statusText = resolveConnectionRowStatusText({
    connection,
    probe,
    helloRejection,
    failureInfo,
    t,
  });
  const latencyMs = probeLatencyMs(probe);
  const latencyText = latencyMs === null ? "—" : formatLatency(latencyMs);
  const statusColorClasses =
    probe?.status === "unavailable" && !unsupported ? "text-destructive" : "text-muted-foreground";

  const handlePressRemove = useCallback(() => {
    onRemove(connection);
  }, [onRemove, connection]);
  const handlePressPin = useCallback(() => {
    onTogglePin(connection);
  }, [onTogglePin, connection]);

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
          {isPinned ? (
            <Badge variant="secondary" data-testid={`host-route-pinned-${connection.id}`}>
              {t("settings.host.connections.pinned")}
            </Badge>
          ) : null}
        </div>
        <span
          className={`text-sm leading-[normal] ${statusColorClasses}`}
          data-testid={`host-route-status-${connection.id}`}
        >
          {statusText}
        </span>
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
            onRetry={onTest}
          />
        ) : null}
      </ItemContent>
      <span
        className="mr-2 shrink-0 font-mono text-sm leading-[normal] tabular-nums text-muted-foreground"
        data-testid={`host-route-latency-${connection.id}`}
      >
        {latencyText}
      </span>
      <ConnectionPinButton
        connectionId={connection.id}
        isPinned={isPinned}
        onToggle={handlePressPin}
      />
      <Button
        variant="outline"
        size="sm"
        onClick={onTest}
        disabled={unsupported || isTesting}
        data-testid={`host-route-test-${connection.id}`}
      >
        {isTesting ? (
          <Spinner data-icon="inline-start" aria-hidden="true" />
        ) : (
          <Activity aria-hidden="true" />
        )}
        {isTesting
          ? t("settings.host.connections.testing")
          : t("settings.host.connections.testAction")}
      </Button>
      <Button variant="outline" size="sm" onClick={handlePressRemove}>
        {t("settings.host.connections.removeAction")}
      </Button>
    </Item>
  );
}
