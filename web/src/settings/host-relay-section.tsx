import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useFetchQuery } from "@/data/query";
import { daemonRelayStatusQueryKey } from "@/data/daemon-relay";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { canManageAccess, canManageDaemon } from "@/devices/access-model";
import { useDaemonPairingOffers } from "@/hosts/use-daemon-pairing-offers";
import { relayEndpointAddressKey } from "@/hosts/relay-endpoints";
import { DaemonConfigGate } from "@/settings/daemon-config-gate";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import type { DaemonPairingOffer, RelayEndpointState } from "@/protocol/messages";
import { RelayEndpointsSection } from "@/settings/relay-endpoints-section";
import { RelayPairingSection, type RelayPairingLoadState } from "@/settings/relay-pairing-section";
import { RelayWebBaseUrlSection } from "@/settings/relay-web-base-url-section";

const NO_OFFERS: readonly DaemonPairingOffer[] = [];

export function HostRelayPage({ serverId }: { serverId: string }) {
  return (
    <div className="flex flex-col">
      <HostRelaySettings serverId={serverId} />
    </div>
  );
}

interface RelayConfigSectionsProps {
  serverId: string;
  statusById: ReadonlyMap<string, RelayEndpointState>;
  canManage: boolean;
  activeRelayEndpoint: string | null;
  onChanged: () => Promise<void>;
}

function RelayConfigSections({
  serverId,
  statusById,
  canManage,
  activeRelayEndpoint,
  onChanged,
}: RelayConfigSectionsProps) {
  const { config, patchConfig } = useDaemonConfig(serverId);
  if (!config) return null;
  return (
    <>
      <RelayEndpointsSection
        serverId={serverId}
        endpoints={config.relayEndpoints}
        statusById={statusById}
        canManage={canManage}
        activeRelayEndpoint={activeRelayEndpoint}
        onChanged={onChanged}
      />
      <RelayWebBaseUrlSection
        key={serverId}
        canManage={canManage}
        configBaseUrl={config.app?.baseUrl ?? ""}
        patchConfig={patchConfig}
        onSaved={onChanged}
      />
    </>
  );
}

function RelayConfigPermissionNotice({ canManage }: { canManage: boolean }) {
  const { t } = useTranslation();
  const messageKey = canManage
    ? "settings.host.relay.permission.read"
    : "settings.host.relay.permission.manage";
  return (
    <SettingsSection
      title={t("settings.host.relay.endpoints.sectionTitle")}
      testID="host-relay-endpoints-section"
    >
      <span
        className="text-sm leading-[normal] text-muted-foreground"
        data-testid="host-relay-manage-permission"
      >
        {t(messageKey)}
      </span>
    </SettingsSection>
  );
}

function HostRelaySettings({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const snapshot = useHostRuntimeSnapshot(serverId);
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const isOnline = snapshot?.connectionStatus === "online";
  const permissions = serverInfo?.permissions;
  const canManage = canManageDaemon(permissions);
  const canViewPairing = canManageAccess(permissions);
  const canReadConfig = permissions === undefined || permissions.includes("daemon.read");

  const statusQuery = useFetchQuery({
    queryKey: daemonRelayStatusQueryKey(serverId),
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonStatus({ includeProviders: false });
    },
    enabled: Boolean(connection && isOnline && canReadConfig),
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
    return relayEndpointAddressKey({ address: active.endpoint, useTls: active.useTls });
  }, [snapshot?.activeConnection]);

  const refetchAfterPatch = useCallback(async () => {
    await statusQuery.refetch();
    if (canViewPairing) await pairingQuery.refetch();
  }, [canViewPairing, pairingQuery, statusQuery]);

  const handleRetryPairing = useCallback(() => {
    void pairingQuery.refetch();
  }, [pairingQuery]);

  let pairingLoadState: RelayPairingLoadState;
  if (pairingQuery.isError) {
    pairingLoadState = { status: "error", message: pairingQuery.error.message };
  } else if (pairingQuery.isPending) {
    pairingLoadState = { status: "loading" };
  } else {
    pairingLoadState = { status: "loaded", offers: pairingQuery.data?.offers ?? NO_OFFERS };
  }

  return (
    <div className="flex flex-col" data-testid="host-relay-settings">
      {canReadConfig ? (
        <DaemonConfigGate serverId={serverId}>
          <RelayConfigSections
            serverId={serverId}
            statusById={statusById}
            canManage={canManage}
            activeRelayEndpoint={activeRelayEndpoint}
            onChanged={refetchAfterPatch}
          />
        </DaemonConfigGate>
      ) : (
        <RelayConfigPermissionNotice canManage={canManage} />
      )}
      <RelayPairingSection
        canViewPairing={canViewPairing}
        loadState={pairingLoadState}
        onRetry={handleRetryPairing}
      />
    </div>
  );
}
