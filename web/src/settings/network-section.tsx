// Port of archive/expo-app:packages/app/src/screens/settings/network-section.tsx: LAN exposure, DOM view.
// The daemon password lives on the Devices screen now and applies live without a restart.
import { CircleAlert, Info } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { Switch } from "@/ui/switch";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { restartDaemonFromSettings } from "@/settings/daemon-restart";
import type { MutableDaemonConfigPatch } from "@/protocol/messages";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { confirmDialog } from "@/utils/confirm-dialog";
import { showAlert } from "@/platform/alert";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { useSessionStore } from "@/stores/session-store";

/**
 * Daemon network settings: LAN exposure. The server enforces the password-before-LAN
 * invariant; LAN exposure still applies on the next daemon start.
 */
export function NetworkSection({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const isConnected = useHostRuntimeIsConnected(serverId);
  const { config, patchConfig } = useDaemonConfig(serverId);
  const daemonConnection = useHostRuntimeConnection(serverId);
  const passwordSet = useSessionStore(
    (state) => state.sessions[serverId]?.serverInfo?.passwordConfigured === true,
  );
  const [error, setError] = useState<string | null>(null);
  const [isBusy, setIsBusy] = useState(false);
  const [needsRestart, setNeedsRestart] = useState(false);

  const allowLanAccess = config?.network?.allowLanAccess === true;
  const tcpPort = config?.network?.tcpPort ?? null;

  const applyPatch = useCallback(
    async (patch: MutableDaemonConfigPatch): Promise<boolean> => {
      setIsBusy(true);
      setError(null);
      try {
        await patchConfig(patch);
        return true;
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
        return false;
      } finally {
        setIsBusy(false);
      }
    },
    [patchConfig],
  );

  const promptRestart = useCallback(() => {
    setNeedsRestart(true);
    void confirmDialog({
      title: t("settings.host.daemon.network.restartPrompt.title"),
      message: t("settings.host.daemon.network.restartPrompt.message"),
      confirmLabel: t("settings.host.daemon.network.restartPrompt.confirm"),
      cancelLabel: t("settings.host.daemon.network.restartPrompt.later"),
      destructive: false,
    })
      .then((confirmed) => {
        if (!confirmed || !daemonConnection) return;
        return restartDaemonFromSettings(`settings_network_change_${serverId}`, {
          restartServer: (reason) => daemonConnection.restartServer(reason),
        }).catch((err) => {
          console.error("[NetworkSection] Failed to restart daemon", err);
          showAlert(t("settings.host.daemon.network.restartPrompt.failedTitle"));
        });
      })
      .catch((err) => {
        console.error("[NetworkSection] Failed to open restart confirmation", err);
      });
  }, [daemonConnection, serverId, t]);

  const handleAllowLanChange = useCallback(
    async (next: boolean) => {
      if (await applyPatch({ network: { allowLanAccess: next } })) {
        promptRestart();
      }
    },
    [applyPatch, promptRestart],
  );

  let lanHint: string;
  if (tcpPort === null) {
    lanHint = t("settings.host.daemon.network.allowLan.noTcp");
  } else if (passwordSet) {
    lanHint = t("settings.host.daemon.network.allowLan.hint", { port: tcpPort });
  } else {
    lanHint = t("settings.host.daemon.network.allowLan.noPassword");
  }

  if (!isConnected) {
    return (
      <SettingsSection title={t("settings.host.daemon.network.sectionTitle")}>
        <ItemGroup>
          <ItemDescription>{t("settings.host.daemon.network.unavailable")}</ItemDescription>
        </ItemGroup>
      </SettingsSection>
    );
  }

  return (
    <SettingsSection title={t("settings.host.daemon.network.sectionTitle")}>
      {error ? (
        <div className="mb-2">
          <Alert variant="destructive" data-testid="host-page-network-error">
            <CircleAlert />
            <AlertTitle>{t("settings.host.daemon.network.saveError")}</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        </div>
      ) : null}
      {needsRestart ? (
        <div className="mb-2">
          <Alert data-testid="host-page-network-restart-hint">
            <Info />
            <AlertTitle>{t("settings.host.daemon.network.restartHint")}</AlertTitle>
          </Alert>
        </div>
      ) : null}
      <ItemGroup data-testid="host-page-network-card">
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.daemon.network.allowLan.title")}</ItemTitle>
            <ItemDescription>{lanHint}</ItemDescription>
          </ItemContent>
          <Switch
            checked={allowLanAccess}
            disabled={isBusy || tcpPort === null || (!passwordSet && !allowLanAccess)}
            onCheckedChange={handleAllowLanChange}
            aria-label={t("settings.host.daemon.network.allowLan.title")}
            data-testid="host-page-network-allow-lan-switch"
          />
        </Item>
      </ItemGroup>
    </SettingsSection>
  );
}
