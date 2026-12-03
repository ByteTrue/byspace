import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { SettingsDetailHeader } from "@/components/settings";
import { router } from "@/platform/navigation";
import { buildSettingsHostSectionRoute } from "@/utils/host-routes";
import { useProviderDetail } from "./internal/provider-detail";
import { ProviderGlyph } from "./internal/provider-glyph";

/** The provider detail page at `/settings/hosts/:serverId/providers/:providerId`. */
export function ProviderDetailPage({
  serverId,
  providerId,
  onBack,
}: {
  serverId: string;
  providerId: string;
  onBack?: () => void;
}) {
  const { t } = useTranslation();
  const handleBack = useCallback(() => {
    if (onBack) {
      onBack();
      return;
    }
    router.replace(buildSettingsHostSectionRoute(serverId, "providers"));
  }, [onBack, serverId]);

  const { label, subtitle, body } = useProviderDetail({
    serverId,
    providerId,
    onRemoved: handleBack,
  });
  const leading = useMemo(
    () => <ProviderGlyph serverId={serverId} provider={providerId} size={24} />,
    [providerId, serverId],
  );

  return (
    <div className="flex flex-col" data-testid={`provider-detail-${providerId}`}>
      <SettingsDetailHeader
        backLabel={t("settings.hostSections.providers")}
        onBack={handleBack}
        backTestID="provider-detail-back"
        leading={leading}
        title={label}
        titleTestID="provider-detail-title"
        subtitle={subtitle}
      />
      {body}
    </div>
  );
}
