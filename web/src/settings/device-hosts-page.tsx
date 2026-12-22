import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import { dismissLegacyHostNotice, useLegacyHostNotice } from "@/hosts/legacy-registry-notice";
import { ChevronRight, Trash2 } from "lucide-react";
import type { TFunction } from "i18next";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import { useThemeObject } from "@/app/theme-object";
import {
  SettingsAddRow,
  SettingsCard,
  SettingsDetailHeader,
  SettingsRow,
  SettingsSection,
} from "@/components/settings";
import { resolveHostIcon } from "@/hosts/appearance";
import { normalizeEndpoint } from "@/protocol/daemon-endpoints";
import { resolveHostRefusal } from "@/hosts/host-refusal";
import { HostConnectionLine, HostIconGlyph, HostLatencyLabel } from "@/hosts/host-icon";
import { isVersionMismatch } from "@/lib/version-display";
import { showAlert } from "@/platform/alert";
import {
  getHostRuntimeStore,
  useHostMutations,
  useHostRuntimeSnapshot,
  useHosts,
  type HostRuntimeConnectionStatus,
} from "@/runtime/host-runtime";
import { HostStatusDot } from "@/widgets/host-status-dot";
import { classifyConnectionFailure, type ConnectionFailure } from "@/hosts/connection-failure";
import type { ConnectionProbeState } from "@/runtime/connection-selection";
import { ConnectionFailureDetails } from "@/hosts/connection-failure-details";
import { HostAppearanceSection } from "@/settings/host-appearance-section";
import { ConnectionsSection, HostConnectionError } from "@/settings/host-page";
import { useSessionStore } from "@/stores/session-store";
import { ICON_SIZE } from "@/styles/theme";
import { orderHostsLocalFirst, type HostProfile } from "@/types/host-connection";
import { Button } from "@/ui/button";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { resolveAppVersion } from "@/utils/app-version";
import { confirmDialog } from "@/utils/confirm-dialog";

function isLocalHostConnection(connection: HostProfile["connections"][number]): boolean {
  if (connection.type === "directSocket" || connection.type === "directPipe") {
    return true;
  }
  if (connection.type !== "directTcp") return false;
  try {
    return normalizeEndpoint(connection.endpoint).toLowerCase().startsWith("localhost:");
  } catch {
    return false;
  }
}

function formatDaemonVersion(version: string | null): string | null {
  const trimmed = version?.trim();
  if (!trimmed) return null;
  return trimmed.startsWith("v") ? trimmed : `v${trimmed}`;
}

function summarizeHostStatus(
  connectionStatus: HostRuntimeConnectionStatus,
  daemonVersion: string | null,
  t: TFunction,
): string | null {
  if (connectionStatus === "offline" || connectionStatus === "error") {
    return t("settings.about.hosts.offline");
  }
  if (connectionStatus === "connecting") return t("settings.about.hosts.connecting");
  return formatDaemonVersion(daemonVersion);
}

function hostRowConnectionType(
  host: HostProfile,
  snapshot: ReturnType<typeof useHostRuntimeSnapshot>,
): HostProfile["connections"][number]["type"] | null {
  return snapshot?.activeConnection?.type ?? host.connections[0]?.type ?? null;
}

function classifyHostRowProbeFailure(
  host: HostProfile,
  snapshot: ReturnType<typeof useHostRuntimeSnapshot>,
  activeProbe: ConnectionProbeState | undefined,
): ConnectionFailure | null {
  if (activeProbe?.status !== "unavailable") return null;
  if (activeProbe.failureInfo) return activeProbe.failureInfo;
  if (!activeProbe.failure) return null;
  return classifyConnectionFailure(
    { message: activeProbe.failure },
    { connectionType: hostRowConnectionType(host, snapshot) },
  );
}

function resolveHostRowFailure(
  host: HostProfile,
  snapshot: ReturnType<typeof useHostRuntimeSnapshot>,
): { failure: ConnectionFailure | null; raw: string | null } {
  const activeConnectionId = snapshot?.activeConnectionId ?? host.preferredConnectionId;
  const activeProbe = activeConnectionId
    ? snapshot?.probeByConnectionId.get(activeConnectionId)
    : undefined;
  const probeFailure = classifyHostRowProbeFailure(host, snapshot, activeProbe);
  const snapshotLastError = snapshot?.lastError;
  let lastFailure = snapshot?.lastFailure ?? probeFailure;
  if (!lastFailure && snapshotLastError) {
    lastFailure = classifyConnectionFailure(
      { message: snapshotLastError },
      {
        connectionType: hostRowConnectionType(host, snapshot),
        helloRejection: snapshot?.helloRejection ?? null,
      },
    );
  }
  const raw =
    snapshotLastError ??
    (activeProbe?.status === "unavailable" ? (activeProbe.failure ?? null) : null);
  return { failure: lastFailure, raw };
}

function hostOnlyHasUnsupportedConnections(host: HostProfile): boolean {
  return (
    host.connections.length > 0 &&
    host.connections.every((connection) => connection.type === "remoteSsh")
  );
}

function HostRow({
  host,
  appVersion,
  onSelect,
}: {
  host: HostProfile;
  appVersion: string;
  onSelect: (serverId: string) => void;
}) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const snapshot = useHostRuntimeSnapshot(host.serverId);
  const daemonVersion = useSessionStore(
    (state) => state.sessions[host.serverId]?.serverInfo?.version ?? null,
  );
  const detectedMachineKind = useSessionStore(
    (state) => state.sessions[host.serverId]?.serverInfo?.machineKind ?? null,
  );
  const appearance = host.appearance;
  const hostIcon = useMemo(
    () => resolveHostIcon({ appearance, detectedMachineKind }),
    [appearance, detectedMachineKind],
  );
  const hostLeading = useMemo(
    () => (
      <div className="flex flex-row items-center gap-2">
        <HostStatusDot serverId={host.serverId} />
        <HostIconGlyph
          icon={hostIcon}
          color={appearance?.color}
          size={ICON_SIZE.sm}
          fallbackColor={theme.colors.foregroundMuted}
        />
      </div>
    ),
    [appearance?.color, host.serverId, hostIcon, theme.colors.foregroundMuted],
  );

  const connectionStatus = snapshot?.connectionStatus ?? "connecting";
  const helloRejection = snapshot?.helloRejection ?? null;
  const unsupportedOnly = hostOnlyHasUnsupportedConnections(host);
  let statusSummary = summarizeHostStatus(connectionStatus, daemonVersion, t);
  if ((connectionStatus === "offline" || connectionStatus === "error") && helloRejection) {
    statusSummary = resolveHostRefusal({
      rejection: helloRejection,
      hostName: host.label,
      t,
      canUpdateApp: true,
      canScanQr: false,
    }).shortStatus;
  }
  if (unsupportedOnly) {
    statusSummary = t("settings.host.connections.unsupported");
  }
  const hasMismatch = connectionStatus === "online" && isVersionMismatch(appVersion, daemonVersion);
  const { failure: lastFailure, raw: failureRaw } = resolveHostRowFailure(host, snapshot);
  const handleRetry = useCallback(() => {
    void getHostRuntimeStore().runProbeCycleNow(host.serverId);
  }, [host.serverId]);
  const latencyTrailing = useMemo(
    () => <HostLatencyLabel serverId={host.serverId} />,
    [host.serverId],
  );
  const hint = useMemo(() => {
    let detail: React.ReactNode = null;
    if (unsupportedOnly) {
      detail = (
        <span
          className="text-xs leading-[normal] text-muted-foreground"
          data-testid={`client-host-unsupported-${host.serverId}`}
        >
          {t("settings.host.connections.remoteSshUnsupported")}
        </span>
      );
    } else if (lastFailure || failureRaw) {
      detail = (
        <ConnectionFailureDetails
          failure={lastFailure}
          raw={failureRaw}
          compact
          inline
          hideSummary
          testID={`client-host-failure-${host.serverId}`}
          onRetry={handleRetry}
        />
      );
    }
    return (
      <div className="flex min-w-0 flex-col gap-1">
        <HostConnectionLine serverId={host.serverId} trailing={latencyTrailing} />
        {detail}
      </div>
    );
  }, [failureRaw, handleRetry, host.serverId, lastFailure, latencyTrailing, t, unsupportedOnly]);

  const handlePress = useCallback(() => {
    onSelect(host.serverId);
  }, [host.serverId, onSelect]);

  return (
    <SettingsRow
      label={host.label}
      leading={hostLeading}
      hint={hint}
      onPress={handlePress}
      testID={`client-host-row-${host.serverId}`}
    >
      <div className="flex flex-row items-center gap-2">
        {statusSummary ? (
          <span
            className={
              hasMismatch
                ? "text-xs leading-[normal] text-status-warning"
                : "text-xs leading-[normal] text-muted-foreground"
            }
          >
            {statusSummary}
          </span>
        ) : null}
        <ChevronRight size={ICON_SIZE.sm} color={theme.colors.foregroundMuted} />
      </div>
    </SettingsRow>
  );
}

export function HostsSection({
  onSelectHost,
  onAddHost,
}: {
  onSelectHost: (serverId: string) => void;
  onAddHost: () => void;
}) {
  const { t } = useTranslation();
  const hosts = useHosts();
  const appVersion = useMemo(() => resolveAppVersion() ?? "", []);
  const orderedHosts = useMemo(() => {
    const localHost = hosts.find((host) => host.connections.some(isLocalHostConnection));
    return orderHostsLocalFirst(hosts, localHost?.serverId ?? null);
  }, [hosts]);

  useEffect(() => {
    getHostRuntimeStore().refreshActiveLatencies(orderedHosts.map((host) => host.serverId));
  }, [orderedHosts]);

  const legacyHostNames = useLegacyHostNotice();
  const dismissLegacy = useCallback(() => dismissLegacyHostNotice(), []);
  const legacyNotice =
    legacyHostNames.length > 0 ? (
      <Alert data-testid="legacy-hosts-upgrade-notice">
        <div className="flex flex-col gap-1">
          <AlertTitle>{t("settings.deviceHosts.legacyUpgradeTitle")}</AlertTitle>
          <AlertDescription>
            {t("settings.deviceHosts.legacyUpgradeMessage", {
              hosts: legacyHostNames.join(", "),
            })}
          </AlertDescription>
        </div>
        <AlertAction>
          <Button type="button" variant="ghost" size="xs" onClick={dismissLegacy}>
            {t("common.actions.dismiss")}
          </Button>
        </AlertAction>
      </Alert>
    ) : null;
  return (
    <SettingsSection title={t("settings.deviceHosts.sectionTitle")}>
      {legacyNotice}
      <SettingsCard testID="client-hosts-card">
        {orderedHosts.map((host) => (
          <HostRow
            key={host.serverId}
            host={host}
            appVersion={appVersion}
            onSelect={onSelectHost}
          />
        ))}
        <SettingsAddRow
          label={t("settings.deviceHosts.addHost")}
          onPress={onAddHost}
          testID="client-hosts-add-button"
        />
      </SettingsCard>
    </SettingsSection>
  );
}

function RemoveHostSection({ host, onRemoved }: { host: HostProfile; onRemoved?: () => void }) {
  const { t } = useTranslation();
  const { removeHost } = useHostMutations();
  const [isRemoving, setIsRemoving] = useState(false);

  const handleRemove = useCallback(() => {
    void confirmDialog({
      title: t("settings.host.daemon.remove.title"),
      message: t("settings.host.daemon.remove.confirmMessage", { name: host.label }),
      confirmLabel: t("settings.host.daemon.remove.confirm"),
      cancelLabel: t("common.actions.cancel"),
      destructive: true,
    })
      .then((confirmed) => {
        if (!confirmed) return;
        setIsRemoving(true);
        void removeHost(host.serverId)
          .then(() => {
            onRemoved?.();
            return;
          })
          .catch((error) => {
            console.error("[DeviceHostsPage] Failed to remove host", error);
            showAlert(
              t("settings.host.daemon.remove.errorTitle"),
              t("settings.host.daemon.remove.errorMessage"),
            );
          })
          .finally(() => setIsRemoving(false));
        return;
      })
      .catch((error) => {
        console.error(
          `[DeviceHostsPage] Failed to open remove confirmation for ${host.label}`,
          error,
        );
        showAlert(
          t("settings.host.daemon.remove.errorTitle"),
          t("settings.host.daemon.remove.dialogFailedMessage"),
        );
      });
  }, [host.label, host.serverId, onRemoved, removeHost, t]);

  return (
    <SettingsSection
      title={t("settings.host.daemon.dangerZone")}
      testID="host-page-remove-host-card"
    >
      <ItemGroup>
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.daemon.remove.title")}</ItemTitle>
            <ItemDescription>{t("settings.host.daemon.remove.hint")}</ItemDescription>
          </ItemContent>
          <Button
            variant="outline"
            size="sm"
            className="text-destructive"
            onClick={handleRemove}
            disabled={isRemoving}
            data-testid="host-page-remove-host-button"
          >
            <Trash2 aria-hidden="true" />
            {isRemoving
              ? t("settings.host.daemon.remove.removing")
              : t("settings.host.daemon.remove.action")}
          </Button>
        </Item>
      </ItemGroup>
    </SettingsSection>
  );
}

export function HostDetailPage({
  serverId,
  onBack,
  onHostRemoved,
}: {
  serverId: string;
  onBack: () => void;
  onHostRemoved: () => void;
}) {
  const { t } = useTranslation();
  const hosts = useHosts();
  const host = hosts.find((entry) => entry.serverId === serverId) ?? null;
  const originLabelFor = useCallback(
    (originServerId: string) =>
      hosts.find((candidate) => candidate.serverId === originServerId)?.label ?? null,
    [hosts],
  );

  if (!host) {
    return (
      <div className="flex flex-col">
        <SettingsDetailHeader
          title={t("settings.host.notFound")}
          backLabel={t("settings.sections.hosts")}
          onBack={onBack}
          backTestID="client-host-detail-back"
        />
        <ItemGroup className="items-center p-4">
          <span className="text-sm leading-[normal] text-muted-foreground">
            {t("settings.host.notFound")}
          </span>
        </ItemGroup>
      </div>
    );
  }

  return (
    <div className="flex flex-col" data-testid="client-host-detail-page">
      <SettingsDetailHeader
        title={host.label}
        backLabel={t("settings.sections.hosts")}
        onBack={onBack}
        backTestID="client-host-detail-back"
      />
      <HostConnectionError serverId={serverId} />
      <ConnectionsSection host={host} originLabelFor={originLabelFor} />
      <HostAppearanceSection host={host} />
      <RemoveHostSection host={host} onRemoved={onHostRemoved} />
    </div>
  );
}
