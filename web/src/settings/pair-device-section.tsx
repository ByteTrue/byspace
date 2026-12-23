// Port of archive/expo-app:packages/app/src/settings/pair-device-section.tsx: the pairing offer (relay consent, QR code, link), DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/pair-device-section.py; edit it directly.
import { useCallback } from "react";
import { Alert, AlertAction, AlertDescription } from "@/ui/alert";
import { useMutation } from "@tanstack/react-query";
import {
  ArrowUpRight,
  CircleAlert,
  Network,
  RotateCw,
  ShieldCheck,
  TriangleAlert,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { useFetchQuery } from "@/data/query";
import { daemonPairingOfferQueryKey } from "@/data/daemon-pairing";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import type { DaemonServerInfo } from "@/stores/session-store";
import type { Theme } from "@/styles/theme";
import { withTheme } from "@/app/theme-object";
import { TailscaleRow } from "@/devices/tailscale-row";
import { SettingsCard, SettingsSection } from "@/components/settings";
import { PairingOfferCard } from "@/hosts/pairing-offer-card";
import { enableOfficialRelayEndpoint } from "@/protocol/relay-endpoints";
import type { DaemonPairingOffer } from "@/protocol/messages";

const RELAY_DOCS_URL = "https://github.com/ByteTrue/byspace/blob/main/SECURITY.md";
const ThemedShieldCheck = withTheme(ShieldCheck);
const ThemedNetwork = withTheme(Network);
const accentBrightColorMapping = (theme: Theme) => ({ color: theme.colors.accentBright });

function canOfferSetPassword(
  serverInfo: DaemonServerInfo | null,
  onOpenPassword: (() => void) | undefined,
): boolean {
  if (!onOpenPassword) return false;
  if (serverInfo?.features?.daemonPasswordManagement !== true) return false;
  if (serverInfo.passwordManagedByEnv === true) return false;
  const permissions = serverInfo.permissions;
  if (!permissions) return true;
  return permissions.includes("daemon.manage") && permissions.includes("access.manage");
}

export interface PairDeviceSectionProps {
  serverId: string;
  onClose: () => void;
  onOpenPassword?: () => void;
}

export function PairDeviceSection({ serverId, onClose, onOpenPassword }: PairDeviceSectionProps) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const runtimeSnapshot = useHostRuntimeSnapshot(serverId);
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const isConnected = runtimeSnapshot?.connectionStatus === "online";
  const isDisconnected =
    runtimeSnapshot?.connectionStatus === "offline" ||
    runtimeSnapshot?.connectionStatus === "error";
  const { config, patchConfig } = useDaemonConfig(serverId);

  const pairingQuery = useFetchQuery({
    queryKey: daemonPairingOfferQueryKey(serverId),
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonPairingOffer();
    },
    enabled: Boolean(connection && isConnected),
    dataShape: "value",
    staleTimeMs: 5 * 60 * 1000,
    retry: 1,
  });

  const enableRelay = useMutation({
    mutationFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      const currentConfig = config ?? (await connection.getDaemonConfig()).config;
      const next = await patchConfig({
        relayEndpoints: enableOfficialRelayEndpoint(currentConfig.relayEndpoints),
      });
      if (!next) throw new Error(t("workspace.terminal.hostDisconnected"));
      return pairingQuery.refetch();
    },
  });

  const handleRetry = useCallback(() => {
    void pairingQuery.refetch();
  }, [pairingQuery]);
  const handleEnableRelay = useCallback(() => {
    enableRelay.mutate();
  }, [enableRelay]);

  return (
    <div data-testid="pair-device-content">
      <PairDeviceBody
        isPending={pairingQuery.isPending}
        isDisconnected={isDisconnected}
        error={pairingQuery.error}
        offers={pairingQuery.data?.offers}
        enablePending={enableRelay.isPending}
        enableError={enableRelay.error}
        onRetry={handleRetry}
        onEnableRelay={handleEnableRelay}
        onClose={onClose}
        passwordConfigured={serverInfo?.passwordConfigured === true}
        canSetPassword={canOfferSetPassword(serverInfo, onOpenPassword)}
        onOpenPassword={onOpenPassword}
      />
      <div className="mt-6">
        <SettingsSection title={t("devices.waysToConnect")}>
          <SettingsCard testID="pair-device-connectivity-card">
            <TailscaleRow serverId={serverId} />
          </SettingsCard>
        </SettingsSection>
      </div>
    </div>
  );
}

interface PairDeviceBodyProps {
  isPending: boolean;
  isDisconnected: boolean;
  error: Error | null;
  offers: readonly DaemonPairingOffer[] | undefined;
  enablePending: boolean;
  enableError: Error | null;
  onRetry: () => void;
  onEnableRelay: () => void;
  onClose: () => void;
  passwordConfigured: boolean;
  canSetPassword: boolean;
  onOpenPassword?: () => void;
}

function PairDeviceBody(props: PairDeviceBodyProps) {
  const { t } = useTranslation();
  if (props.isDisconnected) {
    return (
      <OfferLoadError message={t("workspace.terminal.hostDisconnected")} onRetry={props.onRetry} />
    );
  }
  if (props.isPending) {
    return (
      <span className="block py-6 text-center text-sm leading-[normal] text-muted-foreground">
        {t("pairing.device.loadingOffer")}
      </span>
    );
  }
  if (props.error) {
    return <OfferLoadError message={props.error.message} onRetry={props.onRetry} />;
  }
  if (!props.offers || props.offers.length === 0) {
    return <RelayConsent {...props} />;
  }
  return <PairingOffers {...props} offers={props.offers} />;
}

function OfferLoadError({ message, onRetry }: { message: string; onRetry: () => void }) {
  const { t } = useTranslation();
  return (
    <Alert variant="destructive">
      <CircleAlert />
      <AlertDescription>{message}</AlertDescription>
      <AlertAction>
        <Button variant="outline" size="sm" onClick={onRetry}>
          <RotateCw data-icon="inline-start" />
          {t("pairing.device.retry")}
        </Button>
      </AlertAction>
    </Alert>
  );
}

function UnprotectedPairingAlert(props: PairDeviceBodyProps) {
  const { t } = useTranslation();
  if (props.passwordConfigured) {
    return (
      <Alert data-testid="pairing-password-protected-alert">
        <ShieldCheck />
        <AlertDescription>{t("pairing.device.passwordProtected")}</AlertDescription>
      </Alert>
    );
  }
  return (
    <Alert data-testid="pairing-no-password-alert">
      <TriangleAlert />
      <div className="flex flex-col items-start gap-2">
        <AlertDescription>{t("pairing.device.securityWarning")}</AlertDescription>
        {props.canSetPassword && props.onOpenPassword ? (
          <Button
            variant="secondary"
            size="sm"
            onClick={props.onOpenPassword}
            data-testid="pairing-set-password-button"
          >
            {t("devices.password.setAction")}
          </Button>
        ) : null}
      </div>
    </Alert>
  );
}

function RelayConsent(props: PairDeviceBodyProps) {
  const { t } = useTranslation();
  let enableButtonLabel = t("pairing.device.enableRelay");
  if (props.enablePending) {
    enableButtonLabel = t("pairing.device.enablingRelay");
  } else if (props.enableError) {
    enableButtonLabel = t("pairing.device.retry");
  }
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col items-start gap-2">
        <RelayHeroBadge />
        <span className="text-sm leading-[normal] font-medium text-foreground">
          {t("pairing.device.enableTitle")}
        </span>
        <span className="text-sm leading-[21px] text-muted-foreground">
          {t("pairing.device.enableDescription")}
        </span>
        <Button variant="link" size="sm" asChild>
          <a
            href={RELAY_DOCS_URL}
            target="_blank"
            rel="noreferrer"
            aria-label={t("pairing.device.relayDocsAccessibility")}
          >
            {t("pairing.device.relayDocs")}
            <ArrowUpRight data-icon="inline-end" />
          </a>
        </Button>
      </div>
      {props.enableError ? (
        <Alert variant="destructive">
          <CircleAlert />
          <AlertDescription>{props.enableError.message}</AlertDescription>
        </Alert>
      ) : null}
      <UnprotectedPairingAlert {...props} />
      <div className="flex flex-row gap-3">
        <Button variant="secondary" className="flex-1" onClick={props.onClose}>
          {t("pairing.device.notNow")}
        </Button>
        <Button
          variant="default"
          className="flex-1"
          onClick={props.onEnableRelay}
          disabled={props.enablePending}
        >
          {props.enablePending ? <Spinner data-icon="inline-start" /> : null}
          {enableButtonLabel}
        </Button>
      </div>
      <div className="flex flex-row items-start gap-2 border-t pt-4">
        {/* mt-px: seats the glyph on the hint's first text line */}
        <ThemedNetwork size={14} className="mt-px shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 text-xs leading-[18px] text-muted-foreground">
          {t("pairing.device.directConnectionHint")}
        </span>
      </div>
    </div>
  );
}

function RelayHeroBadge() {
  return (
    <div className="mb-1 flex size-12 items-center justify-center rounded-full border bg-muted">
      <ThemedShieldCheck size={20} themeProps={accentBrightColorMapping} />
    </div>
  );
}

function PairingOffers(props: PairDeviceBodyProps & { offers: readonly DaemonPairingOffer[] }) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col gap-4">
      <span className="text-center text-sm leading-[normal] text-muted-foreground">
        {t("pairing.device.hint")}
      </span>
      {props.offers.map((offer) => (
        <PairingOfferCard
          key={offer.endpointId}
          offer={offer}
          showLabel={props.offers.length > 1}
          testID={`pairing-offer-${offer.endpointId}`}
          copyTestID={`pairing-offer-copy-${offer.endpointId}`}
        />
      ))}
      <UnprotectedPairingAlert {...props} />
    </div>
  );
}
