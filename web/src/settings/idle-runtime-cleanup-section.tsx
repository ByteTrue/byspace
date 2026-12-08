import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";
import { CircleAlert } from "lucide-react";
import { useCallback, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { toErrorMessage } from "@/lib/error-messages";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Spinner } from "@/ui/spinner";
import { Switch } from "@/ui/switch";

/**
 * The daemon collects idle runtimes unless the setting is explicitly false, so an
 * absent key — an older daemon, or a view that never carried it — reads as on.
 */
export function isIdleRuntimeCleanupEnabled(config: MutableDaemonConfig | null): boolean {
  return config?.idleRuntimeCleanup !== false;
}

export function buildIdleRuntimeCleanupPatch(enabled: boolean): MutableDaemonConfigPatch {
  return { idleRuntimeCleanup: enabled };
}

export function IdleRuntimeCleanupSection({ serverId }: { serverId: string }): ReactElement {
  const { t } = useTranslation();
  const { config, isLoading: isConfigLoading, patchConfig } = useDaemonConfig(serverId);
  const [isSaving, setIsSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  const handleCheckedChange = useCallback(
    (next: boolean) => {
      if (isSaving) {
        return;
      }
      setIsSaving(true);
      setSaveError(null);
      // No optimistic flip: the switch keeps showing what the daemon last
      // reported, so a rejected patch leaves it on the persisted value.
      void patchConfig(buildIdleRuntimeCleanupPatch(next))
        .catch((error: unknown) => {
          setSaveError(toErrorMessage(error));
        })
        .finally(() => {
          setIsSaving(false);
        });
    },
    [isSaving, patchConfig],
  );

  if (isConfigLoading && !config) {
    return (
      <SettingsSection
        title={t("settings.host.agents.idleRuntimeCleanup.sectionTitle")}
        info={t("settings.host.agents.idleRuntimeCleanup.sectionHint")}
        testID="idle-runtime-cleanup-section"
      >
        <div
          className="flex min-h-[120px] items-center justify-center text-muted-foreground"
          data-testid="idle-runtime-cleanup-loading"
        >
          <Spinner className="size-6" />
        </div>
      </SettingsSection>
    );
  }

  return (
    <SettingsSection
      title={t("settings.host.agents.idleRuntimeCleanup.sectionTitle")}
      info={t("settings.host.agents.idleRuntimeCleanup.sectionHint")}
      testID="idle-runtime-cleanup-section"
    >
      <ItemGroup data-testid="idle-runtime-cleanup-card">
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.agents.idleRuntimeCleanup.title")}</ItemTitle>
            <ItemDescription>
              {t("settings.host.agents.idleRuntimeCleanup.description")}
            </ItemDescription>
          </ItemContent>
          <Switch
            checked={isIdleRuntimeCleanupEnabled(config)}
            onCheckedChange={handleCheckedChange}
            disabled={isSaving}
            aria-label={t("settings.host.agents.idleRuntimeCleanup.title")}
            data-testid="idle-runtime-cleanup-switch"
          />
        </Item>
      </ItemGroup>

      {saveError ? (
        <Alert variant="destructive" data-testid="idle-runtime-cleanup-save-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.agents.idleRuntimeCleanup.errors.saveTitle")}</AlertTitle>
          <AlertDescription>{saveError}</AlertDescription>
        </Alert>
      ) : null}
    </SettingsSection>
  );
}
