import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useFetchQuery } from "@/data/query";
import { daemonRelayStatusQueryKey } from "@/data/daemon-relay";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { canManageAccess, canManageDaemon } from "@/devices/access-model";
import { useDaemonPairingOffers } from "@/hosts/use-daemon-pairing-offers";
import { DaemonConfigGate } from "@/settings/daemon-config-gate";
import type { DaemonPairingOffer, RelayEndpoint, RelayEndpointState } from "@/protocol/messages";
import { RelayEndpointsSection } from "@/settings/relay-endpoints-section";
import { RelayPairingSection } from "@/settings/relay-pairing-section";
import { RelayWebBaseUrlSection } from "@/settings/relay-web-base-url-section";

const NO_ENDPOINTS: readonly RelayEndpoint[] = [];
const NO_OFFERS: readonly DaemonPairingOffer[] = [];

export function HostRelayPage({ serverId }: { serverId: string }) {
  return (
    <div className="flex flex-col">
      <DaemonConfigGate serverId={serverId}>
        <HostRelaySettings serverId={serverId} />
      </DaemonConfigGate>
    </div>
  );
}

function endpointAddressKey(value: string): string {
  return value.trim().toLowerCase();
}

function HostRelaySettings({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const { config, patchConfig } = useDaemonConfig(serverId);
  const connection = useHostRuntimeConnection(serverId);
  const snapshot = useHostRuntimeSnapshot(serverId);
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const isOnline = snapshot?.connectionStatus === "online";
  const canManage = canManageDaemon(serverInfo?.permissions);
  const canViewPairing = canManageAccess(serverInfo?.permissions);

  const statusQuery = useFetchQuery({
    queryKey: daemonRelayStatusQueryKey(serverId),
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonStatus({ includeProviders: false });
    },
    enabled: Boolean(connection && isOnline),
    dataShape: "value",
    staleTimeMs: 0,
    retry: 1,
    refetchInterval: 2000,
  });

  const pairingQuery = useDaemonPairingOffers({
    serverId,
    enabled: Boolean(connection && isOnline && canViewPairing),
    staleTimeMs: 0,
    retry: 1,
  });

  const endpoints = config?.relayEndpoints ?? NO_ENDPOINTS;
  const statusById = useMemo(() => {
    const map = new Map<string, RelayEndpointState>();
    for (const state of statusQuery.data?.relayEndpoints ?? []) {
      map.set(state.id, state);
    }
    return map;
  }, [statusQuery.data?.relayEndpoints]);

  const activeRelayEndpoint = useMemo(() => {
    const active = snapshot?.activeConnection;
    if (!active || active.type !== "relay") return null;
    return endpointAddressKey(active.endpoint);
  }, [snapshot?.activeConnection]);

  const refetchAfterPatch = useCallback(async () => {
    await statusQuery.refetch();
    if (canViewPairing) await pairingQuery.refetch();
  }, [canViewPairing, pairingQuery, statusQuery]);

  const handleRetryPairing = useCallback(() => {
    void pairingQuery.refetch();
  }, [pairingQuery]);

  if (!config) return null;

  return (
    <div className="flex flex-col" data-testid="host-relay-settings">
      <RelayEndpointsSection
        serverId={serverId}
        endpoints={endpoints}
        statusById={statusById}
        canManage={canManage}
        activeRelayEndpoint={activeRelayEndpoint}
        onChanged={refetchAfterPatch}
      />
      <RelayWebBaseUrlSection
        canManage={canManage}
        configBaseUrl={config.app?.baseUrl ?? ""}
        patchConfig={patchConfig}
        onSaved={refetchAfterPatch}
      />
      <RelayPairingSection
        canViewPairing={canViewPairing}
        isPending={pairingQuery.isPending}
        error={pairingQuery.error}
        offers={pairingQuery.data?.offers ?? NO_OFFERS}
        onRetry={handleRetryPairing}
      />
    </div>
  );
}
