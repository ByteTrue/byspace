import {
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ChangeEvent,
} from "react";
import { useTranslation } from "react-i18next";
import { CircleAlert } from "lucide-react";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { SettingsCard, SettingsRow } from "@/components/settings";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import type { useDaemonConfig } from "@/hooks/use-daemon-config";
import { openWebBaseUrlForm, type WebBaseUrlFormModel } from "@/settings/web-base-url-form-model";

export function RelayWebBaseUrlSection({
  canManage,
  configBaseUrl,
  patchConfig,
  onSaved,
}: {
  canManage: boolean;
  configBaseUrl: string;
  patchConfig: ReturnType<typeof useDaemonConfig>["patchConfig"];
  onSaved: () => Promise<void>;
}) {
  const { t } = useTranslation();
  const patchConfigRef = useRef(patchConfig);
  const onSavedRef = useRef(onSaved);
  patchConfigRef.current = patchConfig;
  onSavedRef.current = onSaved;
  const [model] = useState<WebBaseUrlFormModel>(() =>
    openWebBaseUrlForm({
      initialValue: configBaseUrl,
      async save(normalizedValue) {
        await patchConfigRef.current({ app: { baseUrl: normalizedValue } });
        await onSavedRef.current();
      },
    }),
  );
  useEffect(() => {
    model.applyExternalValue(configBaseUrl);
  }, [model, configBaseUrl]);
  const state = useSyncExternalStore(model.subscribe, model.getState, model.getState);
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => model.setDraft(event.target.value),
    [model],
  );
  const handleSave = useCallback(() => {
    void model.save();
  }, [model]);
  return (
    <SettingsSection
      title={t("settings.host.relay.webBaseUrl.sectionTitle")}
      info={t("settings.host.relay.webBaseUrl.info")}
      testID="host-relay-web-base-url-section"
    >
      {state.phase.status === "failed" ? (
        <Alert variant="destructive" data-testid="host-relay-web-base-url-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.relay.webBaseUrl.errorTitle")}</AlertTitle>
          <AlertDescription>{state.phase.message}</AlertDescription>
        </Alert>
      ) : null}
      <SettingsCard>
        <SettingsRow
          label={t("settings.host.relay.webBaseUrl.label")}
          error={state.invalid ? t("settings.host.relay.webBaseUrl.invalid") : null}
          errorTestID="host-relay-web-base-url-invalid"
          testID="host-relay-web-base-url-row"
        >
          <Input
            id="host-relay-web-base-url-input"
            value={state.draft}
            onChange={handleChange}
            placeholder={t("settings.host.relay.webBaseUrl.placeholder")}
            aria-label={t("settings.host.relay.webBaseUrl.label")}
            aria-invalid={state.invalid ? true : undefined}
            data-testid="host-relay-web-base-url-input"
            disabled={!canManage}
            autoCapitalize="none"
            autoCorrect="off"
            inputMode="url"
            className="w-64"
          />
          {state.phase.status === "saved" ? (
            <span
              className="text-xs leading-[normal] text-status-success"
              data-testid="host-relay-web-base-url-saved"
            >
              {t("settings.host.relay.webBaseUrl.saved")}
            </span>
          ) : null}
          <Button
            variant="outline"
            size="sm"
            onClick={handleSave}
            disabled={!canManage || !state.canSubmit}
            data-testid="host-relay-web-base-url-save"
          >
            {state.phase.status === "saving"
              ? t("settings.host.relay.webBaseUrl.saving")
              : t("settings.host.relay.webBaseUrl.save")}
          </Button>
        </SettingsRow>
      </SettingsCard>
    </SettingsSection>
  );
}
