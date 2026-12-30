import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { SettingsDetailRow } from "@/components/settings";
import { Button } from "@/ui/button";
import { useHostRuntimeSnapshot } from "@/runtime/host-runtime";

import { DevicesSheetBack } from "./devices-sheet-back";
import { PairDeviceModal } from "@/settings/pair-device-modal";

export function usePairDeviceAction(serverId: string, row: boolean) {
  const { t } = useTranslation();
  const [visible, setVisible] = useState(false);
  const handleOpen = useCallback(() => setVisible(true), []);
  const handleClose = useCallback(() => setVisible(false), []);
  return {
    trigger: row ? (
      <SettingsDetailRow
        label={t("settings.host.pairDevices.rowTitle")}
        hint={t("settings.host.pairDevices.rowHint")}
        onPress={handleOpen}
        testID="host-page-pair-device-row"
      />
    ) : (
      <div className="mb-4 flex justify-end">
        <Button variant="secondary" data-testid="devices-pair-button" onClick={handleOpen}>
          {t("settings.host.pairDevices.rowTitle")}
        </Button>
      </div>
    ),
    modal: (
      <>
        {visible && <DevicesSheetBack onClose={handleClose} />}
        <PairDeviceModal
          serverId={serverId}
          visible={visible}
          onClose={handleClose}
          testID={row ? "host-page-pair-device-card" : "devices-pair-sheet"}
        />
      </>
    ),
    close: handleClose,
  };
}

export function PairDeviceHeaderAction({ serverId }: { serverId: string }) {
  const online = useHostRuntimeSnapshot(serverId)?.connectionStatus === "online";
  const pairing = usePairDeviceAction(serverId, false);
  if (!online) return null;
  return (
    <>
      {pairing.trigger}
      {pairing.modal}
    </>
  );
}
