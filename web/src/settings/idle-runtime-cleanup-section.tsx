import { CircleAlert } from "lucide-react";
import { useCallback, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import { useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { toErrorMessage } from "@/lib/error-messages";
import {
  buildIdleRuntimeCleanupPatch,
  isIdleRuntimeCleanupEnabled,
} from "@/settings/idle-runtime-cleanup";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { SettingsRow } from "@/components/settings";
import { Switch } from "@/ui/switch";

export function IdleRuntimeCleanupSection({ serverId }: { serverId: string }): ReactElement {
  const { t } = useTranslation();
  const connected = useHostRuntimeIsConnected(serverId);
  const { config, readError, isFetching, patchConfig } = useDaemonConfig(serverId);
  const [isSaving, setIsSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  const disabled = !connected || !config || isFetching || !!readError || isSaving;
  const handleCheckedChange = useCallback(
    (next: boolean) => {
      if (disabled) {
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
    [disabled, patchConfig],
  );

  return (
    <>
      <SettingsRow
        testID="idle-runtime-cleanup-card"
        label={t("settings.host.tools.idleRuntimeCleanup.title")}
        hint={t("settings.host.tools.idleRuntimeCleanup.description")}
      >
        <Switch
          checked={isIdleRuntimeCleanupEnabled(config)}
          onCheckedChange={handleCheckedChange}
          disabled={disabled}
          aria-label={t("settings.host.tools.idleRuntimeCleanup.title")}
          data-testid="idle-runtime-cleanup-switch"
        />
      </SettingsRow>

      {saveError ? (
        <Alert variant="destructive" data-testid="idle-runtime-cleanup-save-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.tools.idleRuntimeCleanup.errors.saveTitle")}</AlertTitle>
          <AlertDescription>{saveError}</AlertDescription>
        </Alert>
      ) : null}
    </>
  );
}
