import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import { useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { PairDeviceModal } from "@/settings/pair-device-modal";
import { canManageAccess } from "./access-model";
import { PairOrInviteModal } from "./pair-or-invite-modal";

/**
 * The Devices header action. A host with accounts offers `Pair or invite` to whoever may manage
 * access and nothing to anyone else; a host without account service keeps `Pair a device`.
 */
export function PairDeviceHeaderAction({ serverId }: { serverId: string }) {
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo ?? null);
  if (serverInfo?.features?.daemonAccounts !== true) {
    return <LegacyPairDeviceAction serverId={serverId} />;
  }
  return canManageAccess(serverInfo.permissions) ? (
    <PairOrInviteAction serverId={serverId} />
  ) : null;
}

function PairOrInviteAction({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const online = useHostRuntimeSnapshot(serverId)?.connectionStatus === "online";
  const [visible, setVisible] = useState(false);
  const handleOpen = useCallback(() => setVisible(true), []);
  const handleClose = useCallback(() => setVisible(false), []);
  if (!online) return null;
  return (
    <div className="mb-4 flex justify-end">
      <Button variant="secondary" data-testid="devices-pair-button" onClick={handleOpen}>
        {t("devices.invite.title")}
      </Button>
      <PairOrInviteModal serverId={serverId} visible={visible} onClose={handleClose} />
    </div>
  );
}

function LegacyPairDeviceAction({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const online = useHostRuntimeSnapshot(serverId)?.connectionStatus === "online";
  const [visible, setVisible] = useState(false);
  const handleOpen = useCallback(() => setVisible(true), []);
  const handleClose = useCallback(() => setVisible(false), []);
  if (!online) return null;
  return (
    <div className="mb-4 flex justify-end">
      <Button variant="secondary" data-testid="devices-pair-button" onClick={handleOpen}>
        {t("settings.host.pairDevices.rowTitle")}
      </Button>
      <PairDeviceModal
        serverId={serverId}
        visible={visible}
        onClose={handleClose}
        testID="devices-pair-sheet"
      />
    </div>
  );
}
