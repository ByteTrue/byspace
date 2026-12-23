import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { SettingsCard, SettingsDetailRow, SettingsSection } from "@/components/settings";
import { PairDeviceModal } from "@/settings/pair-device-modal";
import { TailscaleRow } from "./tailscale-row";

export interface WaysToConnectProps {
  serverId: string;
  onOpenRelay?: () => void;
}

export function TailscaleSection({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  return (
    <SettingsSection title={t("devices.waysToConnect")}>
      <SettingsCard testID="devices-connectivity-card">
        <TailscaleRow serverId={serverId} />
      </SettingsCard>
    </SettingsSection>
  );
}

export function WaysToConnect({ serverId, onOpenRelay }: WaysToConnectProps) {
  const { t } = useTranslation();
  const [pairing, setPairing] = useState(false);
  const openPairing = useCallback(() => {
    if (onOpenRelay) {
      onOpenRelay();
      return;
    }
    setPairing(true);
  }, [onOpenRelay]);
  const closePairing = useCallback(() => setPairing(false), []);
  return (
    <SettingsSection title={t("devices.waysToConnect")}>
      <SettingsCard>
        <SettingsDetailRow
          label={t("devices.relay.title")}
          hint={t("devices.relay.hint")}
          onPress={openPairing}
          testID="devices-relay"
        />
        <TailscaleRow serverId={serverId} />
      </SettingsCard>
      {onOpenRelay ? null : (
        <PairDeviceModal
          serverId={serverId}
          visible={pairing}
          onClose={closePairing}
          testID="devices-relay-pairing"
        />
      )}
    </SettingsSection>
  );
}
