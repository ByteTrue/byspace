import { useCallback, useMemo } from "react";
import { OverlayLayerProvider } from "@/lib/overlay-root";
import { ProviderDetailSheet } from "@/provider-settings/provider-detail-sheet";
import { useProviderSettingsStore } from "@/settings/provider-settings-store";

export function ProviderSettingsHost() {
  const serverId = useProviderSettingsStore((state) => state.serverId);
  const provider = useProviderSettingsStore((state) => state.provider);
  const visible = useProviderSettingsStore((state) => state.visible);
  const overlayParentLayer = useProviderSettingsStore((state) => state.overlayParentLayer);
  const close = useProviderSettingsStore((state) => state.close);

  const handleClose = useCallback(() => {
    close();
  }, [close]);

  const target = useMemo(
    () => (visible && serverId && provider ? { serverId, provider } : null),
    [provider, serverId, visible],
  );

  return (
    <OverlayLayerProvider layer={overlayParentLayer}>
      <ProviderDetailSheet target={target} onClose={handleClose} />
    </OverlayLayerProvider>
  );
}
