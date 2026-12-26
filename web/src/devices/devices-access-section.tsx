import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { SettingsCard, SettingsDetailRow, SettingsSection } from "@/components/settings";
import { useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import type { ServerInfoStatusPayload } from "@/protocol/server-info";
import {
  CHANGE_PASSWORD,
  SET_PASSWORD,
  type DaemonPasswordOperation,
} from "./daemon-password-form-model";
import { DaemonPasswordSheet } from "./daemon-password-sheet";
import { DevicesAccessControlSection } from "./access-control-section";

export interface DevicesPasswordSummaryInput {
  serverInfo: Pick<
    ServerInfoStatusPayload,
    "features" | "permissions" | "passwordConfigured" | "passwordManagedByEnv"
  > | null;
  isOnline: boolean;
}

export function canManageDaemonPassword(
  serverInfo: DevicesPasswordSummaryInput["serverInfo"],
): boolean {
  if (!serverInfo) return false;
  if (serverInfo.features?.daemonPasswordManagement !== true) return false;
  const permissions = serverInfo.permissions;
  if (!permissions) return true;
  return permissions.includes("daemon.manage") && permissions.includes("access.manage");
}

export function DevicesAccessCard({
  serverInfo,
  isOnline,
  onOpenPassword,
}: {
  serverInfo: DevicesPasswordSummaryInput["serverInfo"];
  isOnline: boolean;
  onOpenPassword: (mode: DaemonPasswordOperation["mode"]) => void;
}) {
  const { t } = useTranslation();
  const handleOpen = useCallback(() => {
    if (!serverInfo) return;
    onOpenPassword(serverInfo.passwordConfigured === true ? "change" : "set");
  }, [onOpenPassword, serverInfo]);
  if (!isOnline || !canManageDaemonPassword(serverInfo)) {
    return null;
  }
  const passwordConfigured = serverInfo?.passwordConfigured === true;
  const passwordManagedByEnv = serverInfo?.passwordManagedByEnv === true;

  let summary: string;
  let hint: string;
  if (passwordManagedByEnv) {
    summary = t("devices.access.passwordEnvSummary");
    hint = t("devices.access.passwordEnvHint");
  } else if (passwordConfigured) {
    summary = t("devices.access.passwordSetSummary");
    hint = t("devices.access.passwordSetHint");
  } else {
    summary = t("devices.access.passwordNotSetSummary");
    hint = t("devices.access.passwordNotSetHint");
  }

  return (
    <SettingsSection title={t("devices.access.title")}>
      <SettingsCard testID="devices-access-card">
        <SettingsDetailRow
          label={t("devices.access.passwordLabel")}
          value={summary}
          hint={hint}
          disabled={passwordManagedByEnv}
          onPress={handleOpen}
          testID="devices-password-row"
        />
      </SettingsCard>
    </SettingsSection>
  );
}

export function DevicesAccessSection({ serverId }: { serverId: string }) {
  const snapshot = useHostRuntimeSnapshot(serverId);
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  const isOnline = snapshot?.connectionStatus === "online";
  const [passwordSheetMode, setPasswordSheetMode] = useState<
    DaemonPasswordOperation["mode"] | null
  >(null);
  const handleOpenPassword = useCallback((mode: DaemonPasswordOperation["mode"]) => {
    setPasswordSheetMode(mode);
  }, []);
  const handleClosePassword = useCallback(() => {
    setPasswordSheetMode(null);
  }, []);

  if (serverInfo?.features?.daemonAccounts === true) {
    return (
      <DevicesAccessControlSection
        serverId={serverId}
        serverInfo={serverInfo}
        isOnline={isOnline}
      />
    );
  }

  return (
    <>
      <DevicesAccessCard
        serverInfo={serverInfo}
        isOnline={isOnline}
        onOpenPassword={handleOpenPassword}
      />
      <DaemonPasswordSheet
        serverId={serverId}
        visible={passwordSheetMode !== null}
        serverInfo={serverInfo}
        operation={passwordSheetMode === "change" ? CHANGE_PASSWORD : SET_PASSWORD}
        onClose={handleClosePassword}
      />
    </>
  );
}
