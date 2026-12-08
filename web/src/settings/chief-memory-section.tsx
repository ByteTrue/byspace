import type { ChiefConfig, ChiefConfigPatch } from "@/protocol/messages";
import type { TFunction } from "i18next";
import { CircleAlert } from "lucide-react";
import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ChangeEvent,
  type ReactElement,
} from "react";
import { useTranslation } from "react-i18next";
import { useChiefStatus } from "@/chief/use-chief-missions";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { toErrorMessage } from "@/lib/error-messages";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Input } from "@/ui/input";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Spinner } from "@/ui/spinner";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";

export const TIMEZONE_MODE_AUTO = "auto";
export const TIMEZONE_MODE_MANUAL = "manual";

/** Mirrors chief.DefaultSessionTTLMinutes: an unset window archives after this many idle minutes. */
export const DEFAULT_IDLE_WINDOW_MINUTES = 15;

export interface ChiefMemoryDraft {
  idleWindowMinutes: string;
  timezone: string;
  timezoneMode: string;
  dreamCron: string;
  dreamModelOverride: string;
}

export interface ChiefMemoryValidationResult {
  idleWindowError: string | null;
  hasErrors: boolean;
}

/**
 * The draft mirrors how the daemon reads the config: the canonical idle window key first, then the
 * documented alias, then the default; and a zone pinned without a mode counts as manual.
 */
export function buildChiefMemoryDraft(chief: ChiefConfig | undefined): ChiefMemoryDraft {
  const timezone = chief?.timezone?.trim() ?? "";
  const persistedMode = chief?.timezoneMode?.trim() ?? "";
  const idleWindowMinutes =
    chief?.sessionTtlMinutes ?? chief?.idleCompactAfterMinutes ?? DEFAULT_IDLE_WINDOW_MINUTES;
  return {
    idleWindowMinutes: String(idleWindowMinutes),
    timezone,
    timezoneMode: persistedMode || (timezone ? TIMEZONE_MODE_MANUAL : TIMEZONE_MODE_AUTO),
    dreamCron: chief?.dream?.cron ?? "",
    dreamModelOverride: chief?.dream?.modelOverride ?? "",
  };
}

/** Text that is no number at all cannot be sent; everything numeric is left to the daemon. */
export function parseIdleWindowMinutes(raw: string): number | null {
  const text = raw.trim();
  if (text === "") {
    return null;
  }
  const value = Number(text);
  return Number.isFinite(value) ? value : null;
}

export function validateChiefMemoryDraft(
  draft: ChiefMemoryDraft,
  t: TFunction,
): ChiefMemoryValidationResult {
  const idleWindowError =
    parseIdleWindowMinutes(draft.idleWindowMinutes) === null
      ? t("settings.host.chiefMemory.errors.invalidIdleWindow")
      : null;
  return { idleWindowError, hasErrors: Boolean(idleWindowError) };
}

/**
 * Always writes the canonical idle window key, so a config that still carries the alias gets the
 * value the card shows. In auto mode the pin is dropped rather than left behind as a value the
 * daemon would ignore.
 */
export function buildChiefMemoryPatch(draft: ChiefMemoryDraft): ChiefConfigPatch | null {
  const idleWindowMinutes = parseIdleWindowMinutes(draft.idleWindowMinutes);
  if (idleWindowMinutes === null) {
    return null;
  }
  return {
    sessionTtlMinutes: idleWindowMinutes,
    timezone: draft.timezoneMode === TIMEZONE_MODE_AUTO ? "" : draft.timezone.trim(),
    timezoneMode: draft.timezoneMode,
    dream: {
      cron: draft.dreamCron.trim(),
      modelOverride: draft.dreamModelOverride.trim(),
    },
  };
}

export function chiefMemoryDraftsEqual(a: ChiefMemoryDraft, b: ChiefMemoryDraft): boolean {
  return (
    a.idleWindowMinutes === b.idleWindowMinutes &&
    a.timezone === b.timezone &&
    a.timezoneMode === b.timezoneMode &&
    a.dreamCron === b.dreamCron &&
    a.dreamModelOverride === b.dreamModelOverride
  );
}

export function ChiefMemorySection({ serverId }: { serverId: string }): ReactElement {
  const { t } = useTranslation();
  const { config, isLoading: isConfigLoading, patchConfig } = useDaemonConfig(serverId);
  const { status: chiefStatus, refresh: refreshChiefStatus } = useChiefStatus({
    serverId,
    enabled: true,
  });

  const persistedDraft = useMemo(() => buildChiefMemoryDraft(config?.chief), [config?.chief]);
  const [draft, setDraft] = useState<ChiefMemoryDraft>(persistedDraft);
  const [isSaving, setIsSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  useEffect(() => {
    setDraft(persistedDraft);
    setSaveError(null);
  }, [persistedDraft]);

  const validation = useMemo(() => validateChiefMemoryDraft(draft, t), [draft, t]);
  const isDirty = useMemo(
    () => !chiefMemoryDraftsEqual(draft, persistedDraft),
    [draft, persistedDraft],
  );
  const isAutoMode = draft.timezoneMode === TIMEZONE_MODE_AUTO;
  // The zone Chief schedules in, which is the host zone unless a manual pin loaded.
  const effectiveTimezone = chiefStatus?.timezone?.trim() ?? "";

  const handleIdleWindowChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    const { value } = event.target;
    setDraft((current) => ({ ...current, idleWindowMinutes: value }));
    setSaveError(null);
  }, []);

  const handleTimezoneChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    const { value } = event.target;
    setDraft((current) => ({ ...current, timezone: value }));
    setSaveError(null);
  }, []);

  const handleDreamCronChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    const { value } = event.target;
    setDraft((current) => ({ ...current, dreamCron: value }));
    setSaveError(null);
  }, []);

  const handleDreamModelOverrideChange = useCallback((event: ChangeEvent<HTMLInputElement>) => {
    const { value } = event.target;
    setDraft((current) => ({ ...current, dreamModelOverride: value }));
    setSaveError(null);
  }, []);

  const handleTimezoneModeChange = useCallback((value: string) => {
    setDraft((current) => ({ ...current, timezoneMode: value }));
    setSaveError(null);
  }, []);

  const handleReset = useCallback(() => {
    if (isSaving) {
      return;
    }
    setDraft(persistedDraft);
    setSaveError(null);
  }, [isSaving, persistedDraft]);

  const handleSave = useCallback(async () => {
    if (isSaving || validation.hasErrors) {
      return;
    }
    const chiefPatch = buildChiefMemoryPatch(draft);
    if (!chiefPatch) {
      return;
    }
    setIsSaving(true);
    setSaveError(null);
    try {
      await patchConfig({ chief: chiefPatch });
      await refreshChiefStatus();
    } catch (error) {
      setSaveError(toErrorMessage(error));
    } finally {
      setIsSaving(false);
    }
  }, [draft, isSaving, patchConfig, refreshChiefStatus, validation.hasErrors]);

  const handleSaveClick = useCallback(() => {
    void handleSave();
  }, [handleSave]);

  if (isConfigLoading && !config) {
    return (
      <SettingsSection
        title={t("settings.host.chiefMemory.sectionTitle")}
        info={t("settings.host.chiefMemory.sectionHint")}
        testID="chief-memory-section"
      >
        <div
          className="flex min-h-[120px] items-center justify-center text-muted-foreground"
          data-testid="chief-memory-loading"
        >
          <Spinner className="size-6" />
        </div>
      </SettingsSection>
    );
  }

  return (
    <SettingsSection
      title={t("settings.host.chiefMemory.sectionTitle")}
      info={t("settings.host.chiefMemory.sectionHint")}
      testID="chief-memory-section"
    >
      <ItemGroup data-testid="chief-memory-card">
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.chiefMemory.idleWindow.title")}</ItemTitle>
            <ItemDescription>{t("settings.host.chiefMemory.idleWindow.hint")}</ItemDescription>
            {validation.idleWindowError ? (
              <ItemDescription
                className="text-destructive"
                data-testid="chief-memory-idle-window-error"
              >
                {validation.idleWindowError}
              </ItemDescription>
            ) : null}
          </ItemContent>
          <Input
            type="number"
            min={0}
            step={1}
            value={draft.idleWindowMinutes}
            onChange={handleIdleWindowChange}
            disabled={isSaving}
            placeholder={t("settings.host.chiefMemory.idleWindow.placeholder")}
            className="w-28 text-right tabular-nums"
            aria-label={t("settings.host.chiefMemory.idleWindow.title")}
            data-testid="chief-memory-idle-window-input"
          />
        </Item>

        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.chiefMemory.timezoneMode.title")}</ItemTitle>
            <ItemDescription>{t("settings.host.chiefMemory.timezoneMode.hint")}</ItemDescription>
          </ItemContent>
          <Tabs
            value={draft.timezoneMode}
            onValueChange={handleTimezoneModeChange}
            data-testid="chief-memory-timezone-mode-tabs"
          >
            <TabsList>
              <TabsTrigger
                value={TIMEZONE_MODE_AUTO}
                disabled={isSaving}
                data-testid="chief-memory-timezone-mode-auto"
              >
                {t("settings.host.chiefMemory.timezoneMode.auto")}
              </TabsTrigger>
              <TabsTrigger
                value={TIMEZONE_MODE_MANUAL}
                disabled={isSaving}
                data-testid="chief-memory-timezone-mode-manual"
              >
                {t("settings.host.chiefMemory.timezoneMode.manual")}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        </Item>

        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.chiefMemory.timezone.title")}</ItemTitle>
            <ItemDescription>{t("settings.host.chiefMemory.timezone.hint")}</ItemDescription>
            {effectiveTimezone ? (
              <ItemDescription data-testid="chief-memory-effective-timezone">
                {t("settings.host.chiefMemory.timezone.effective", { zone: effectiveTimezone })}
              </ItemDescription>
            ) : null}
          </ItemContent>
          <Input
            value={isAutoMode ? effectiveTimezone : draft.timezone}
            onChange={handleTimezoneChange}
            disabled={isSaving || isAutoMode}
            placeholder={t("settings.host.chiefMemory.timezone.placeholder")}
            className="w-56"
            aria-label={t("settings.host.chiefMemory.timezone.title")}
            data-testid="chief-memory-timezone-input"
          />
        </Item>

        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.chiefMemory.dreamCron.title")}</ItemTitle>
            <ItemDescription>{t("settings.host.chiefMemory.dreamCron.hint")}</ItemDescription>
          </ItemContent>
          <Input
            value={draft.dreamCron}
            onChange={handleDreamCronChange}
            disabled={isSaving}
            placeholder={t("settings.host.chiefMemory.dreamCron.placeholder")}
            className="w-56"
            aria-label={t("settings.host.chiefMemory.dreamCron.title")}
            data-testid="chief-memory-dream-cron-input"
          />
        </Item>

        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.chiefMemory.dreamModelOverride.title")}</ItemTitle>
            <ItemDescription>
              {t("settings.host.chiefMemory.dreamModelOverride.hint")}
            </ItemDescription>
          </ItemContent>
          <Input
            value={draft.dreamModelOverride}
            onChange={handleDreamModelOverrideChange}
            disabled={isSaving}
            placeholder={t("settings.host.chiefMemory.dreamModelOverride.placeholder")}
            className="w-56"
            aria-label={t("settings.host.chiefMemory.dreamModelOverride.title")}
            data-testid="chief-memory-dream-model-override-input"
          />
        </Item>
      </ItemGroup>

      {saveError ? (
        <Alert variant="destructive" data-testid="chief-memory-save-error">
          <CircleAlert />
          <AlertTitle>{t("settings.host.chiefMemory.errors.saveTitle")}</AlertTitle>
          <AlertDescription>{saveError}</AlertDescription>
        </Alert>
      ) : null}

      <div className="flex items-center justify-end gap-2">
        <Button
          variant="outline"
          size="sm"
          type="button"
          disabled={!isDirty || isSaving}
          onClick={handleReset}
          data-testid="chief-memory-reset"
        >
          {t("settings.host.chiefMemory.actions.reset")}
        </Button>
        <Button
          size="sm"
          type="button"
          disabled={!isDirty || isSaving || validation.hasErrors}
          onClick={handleSaveClick}
          data-testid="chief-memory-save"
        >
          {isSaving ? <Spinner data-icon="inline-start" /> : null}
          {isSaving
            ? t("settings.host.chiefMemory.actions.saving")
            : t("settings.host.chiefMemory.actions.save")}
        </Button>
      </div>
    </SettingsSection>
  );
}
