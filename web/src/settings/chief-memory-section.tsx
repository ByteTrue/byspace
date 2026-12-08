import type { ChiefConfig, ChiefConfigPatch, ChiefRuntimeStatus } from "@/protocol/messages";
import type { TFunction } from "i18next";
import { CircleAlert } from "lucide-react";
import { useCallback, useId, useMemo, useState, type ChangeEvent, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import { useChiefStatus } from "@/chief/use-chief-missions";
import { SettingsCard } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { toErrorMessage } from "@/lib/error-messages";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldLabel,
  FieldTitle,
} from "@/ui/field";
import { Input } from "@/ui/input";
import { Item } from "@/ui/item";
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
  timezoneError: string | null;
  hasErrors: boolean;
}

/**
 * The daemon infers manual for a zone pinned without a mode, and reports the mode it actually runs
 * in. A stored mode it does not honour would leave both tabs unselected, so the card shows the
 * mode Chief schedules in and keeps it selectable.
 */
function resolveTimezoneMode(
  persistedMode: string,
  timezone: string,
  effectiveMode: ChiefRuntimeStatus["timezoneMode"] | undefined,
): string {
  if (persistedMode === TIMEZONE_MODE_AUTO || persistedMode === TIMEZONE_MODE_MANUAL) {
    return persistedMode;
  }
  if (persistedMode === "" && timezone !== "") {
    return TIMEZONE_MODE_MANUAL;
  }
  return effectiveMode === TIMEZONE_MODE_MANUAL ? TIMEZONE_MODE_MANUAL : TIMEZONE_MODE_AUTO;
}

/**
 * The draft mirrors how the daemon reads the config: the canonical idle window key first, then the
 * documented alias, then the default; and a zone pinned without a mode counts as manual.
 */
export function buildChiefMemoryDraft(
  chief: ChiefConfig | undefined,
  effectiveTimezoneMode?: ChiefRuntimeStatus["timezoneMode"],
): ChiefMemoryDraft {
  const timezone = chief?.timezone?.trim() ?? "";
  const persistedMode = chief?.timezoneMode?.trim() ?? "";
  const idleWindowMinutes =
    chief?.sessionTtlMinutes ?? chief?.idleCompactAfterMinutes ?? DEFAULT_IDLE_WINDOW_MINUTES;
  return {
    idleWindowMinutes: String(idleWindowMinutes),
    timezone,
    timezoneMode: resolveTimezoneMode(persistedMode, timezone, effectiveTimezoneMode),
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

function idleWindowErrorFor(draft: ChiefMemoryDraft, t: TFunction): string | null {
  if (parseIdleWindowMinutes(draft.idleWindowMinutes) !== null) {
    return null;
  }
  return draft.idleWindowMinutes.trim() === ""
    ? t("settings.host.chiefMemory.errors.requiredIdleWindow")
    : t("settings.host.chiefMemory.errors.invalidIdleWindow");
}

export function validateChiefMemoryDraft(
  draft: ChiefMemoryDraft,
  t: TFunction,
): ChiefMemoryValidationResult {
  const idleWindowError = idleWindowErrorFor(draft, t);
  // An empty pin in manual mode would silently fall back to the host zone, so it never reaches
  // the daemon.
  const timezoneError =
    draft.timezoneMode === TIMEZONE_MODE_MANUAL && draft.timezone.trim() === ""
      ? t("settings.host.chiefMemory.errors.requiredTimezone")
      : null;
  return { idleWindowError, timezoneError, hasErrors: Boolean(idleWindowError || timezoneError) };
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

type ChiefMemoryFieldChange = (field: keyof ChiefMemoryDraft, value: string) => void;

interface ChiefMemoryForm {
  draft: ChiefMemoryDraft;
  validation: ChiefMemoryValidationResult;
  isDirty: boolean;
  saveError: string | null;
  setSaveError: (message: string | null) => void;
  updateField: ChiefMemoryFieldChange;
  reset: () => void;
}

function useChiefMemoryForm(persistedDraft: ChiefMemoryDraft, t: TFunction): ChiefMemoryForm {
  const [seededDraft, setSeededDraft] = useState(persistedDraft);
  const [draft, setDraft] = useState(persistedDraft);
  const [saveError, setSaveError] = useState<string | null>(null);

  // Late data: adopt the values this card owns when the daemon sends new ones, and never over an
  // edit in progress. Re-seeding against the last seeded values keeps an unrelated config push
  // from resetting the form.
  if (!chiefMemoryDraftsEqual(seededDraft, persistedDraft)) {
    setSeededDraft(persistedDraft);
    if (chiefMemoryDraftsEqual(draft, seededDraft)) {
      setDraft(persistedDraft);
      setSaveError(null);
    }
  }

  const validation = useMemo(() => validateChiefMemoryDraft(draft, t), [draft, t]);

  const updateField = useCallback<ChiefMemoryFieldChange>((field, value) => {
    setDraft((current) => ({ ...current, [field]: value }));
    setSaveError(null);
  }, []);

  const reset = useCallback(() => {
    setDraft(seededDraft);
    setSaveError(null);
  }, [seededDraft]);

  return {
    draft,
    validation,
    isDirty: !chiefMemoryDraftsEqual(draft, seededDraft),
    saveError,
    setSaveError,
    updateField,
    reset,
  };
}

function ChiefMemoryAlert({
  testID,
  title,
  message,
}: {
  testID: string;
  title: string;
  message: string;
}): ReactElement {
  return (
    <Alert variant="destructive" role="alert" data-testid={testID}>
      <CircleAlert />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{message}</AlertDescription>
    </Alert>
  );
}

function ChiefMemoryLoading(): ReactElement {
  const { t } = useTranslation();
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

function ChiefMemoryStatusError({ message }: { message: string }): ReactElement {
  const { t } = useTranslation();
  return (
    <SettingsSection
      title={t("settings.host.chiefMemory.sectionTitle")}
      info={t("settings.host.chiefMemory.sectionHint")}
      testID="chief-memory-section"
    >
      <ChiefMemoryAlert
        testID="chief-memory-status-error"
        title={t("settings.host.chiefMemory.errors.statusTitle")}
        message={message}
      />
    </SettingsSection>
  );
}

function ChiefMemoryIdleWindowField({
  id,
  errorId,
  value,
  error,
  disabled,
  onChange,
}: {
  id: string;
  errorId: string;
  value: string;
  error: string | null;
  disabled: boolean;
  onChange: ChiefMemoryFieldChange;
}): ReactElement {
  const { t } = useTranslation();
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      onChange("idleWindowMinutes", event.target.value);
    },
    [onChange],
  );
  return (
    <Item variant="outline">
      <Field orientation="horizontal" data-invalid={Boolean(error)}>
        <FieldContent>
          <FieldLabel htmlFor={id}>{t("settings.host.chiefMemory.idleWindow.title")}</FieldLabel>
          <FieldDescription>{t("settings.host.chiefMemory.idleWindow.hint")}</FieldDescription>
          <FieldError id={errorId} data-testid="chief-memory-idle-window-error">
            {error}
          </FieldError>
        </FieldContent>
        <Input
          id={id}
          type="number"
          min={0}
          step={1}
          value={value}
          onChange={handleChange}
          disabled={disabled}
          placeholder={t("settings.host.chiefMemory.idleWindow.placeholder")}
          className="w-28 text-right tabular-nums"
          aria-invalid={Boolean(error)}
          aria-describedby={error ? errorId : undefined}
          data-testid="chief-memory-idle-window-input"
        />
      </Field>
    </Item>
  );
}

function ChiefMemoryTimezoneField({
  timezoneId,
  timezoneErrorId,
  mode,
  timezone,
  error,
  status,
  disabled,
  onChange,
}: {
  timezoneId: string;
  timezoneErrorId: string;
  mode: string;
  timezone: string;
  error: string | null;
  status: ChiefRuntimeStatus;
  disabled: boolean;
  onChange: ChiefMemoryFieldChange;
}): ReactElement {
  const { t } = useTranslation();
  const isAutoMode = mode === TIMEZONE_MODE_AUTO;
  // The zone Chief schedules in, which is the host zone unless a manual pin loaded.
  const effectiveTimezone = status.timezone.trim();
  const handleModeChange = useCallback(
    (value: string) => {
      onChange("timezoneMode", value);
    },
    [onChange],
  );
  const handleTimezoneChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      onChange("timezone", event.target.value);
    },
    [onChange],
  );
  return (
    <>
      <Item variant="outline">
        <Field orientation="horizontal">
          <FieldContent>
            <FieldTitle>{t("settings.host.chiefMemory.timezoneMode.title")}</FieldTitle>
            <FieldDescription>{t("settings.host.chiefMemory.timezoneMode.hint")}</FieldDescription>
          </FieldContent>
          <Tabs
            value={mode}
            onValueChange={handleModeChange}
            data-testid="chief-memory-timezone-mode-tabs"
          >
            <TabsList aria-label={t("settings.host.chiefMemory.timezoneMode.title")}>
              <TabsTrigger
                value={TIMEZONE_MODE_AUTO}
                disabled={disabled}
                data-testid="chief-memory-timezone-mode-auto"
              >
                {t("settings.host.chiefMemory.timezoneMode.auto")}
              </TabsTrigger>
              <TabsTrigger
                value={TIMEZONE_MODE_MANUAL}
                disabled={disabled}
                data-testid="chief-memory-timezone-mode-manual"
              >
                {t("settings.host.chiefMemory.timezoneMode.manual")}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        </Field>
      </Item>

      <Item variant="outline">
        <Field orientation="horizontal" data-invalid={Boolean(error)}>
          <FieldContent>
            <FieldLabel htmlFor={timezoneId}>
              {t("settings.host.chiefMemory.timezone.title")}
            </FieldLabel>
            <FieldDescription>{t("settings.host.chiefMemory.timezone.hint")}</FieldDescription>
            <FieldDescription data-testid="chief-memory-effective-timezone">
              {t("settings.host.chiefMemory.timezone.effective", { zone: effectiveTimezone })}
            </FieldDescription>
            <FieldError id={timezoneErrorId} data-testid="chief-memory-timezone-error">
              {error}
            </FieldError>
          </FieldContent>
          <Input
            id={timezoneId}
            value={isAutoMode ? "" : timezone}
            onChange={handleTimezoneChange}
            disabled={disabled || isAutoMode}
            placeholder={t("settings.host.chiefMemory.timezone.placeholder")}
            className="w-56"
            aria-invalid={Boolean(error)}
            aria-describedby={error ? timezoneErrorId : undefined}
            data-testid="chief-memory-timezone-input"
          />
        </Field>
      </Item>
    </>
  );
}

function ChiefMemoryTextField({
  id,
  label,
  hint,
  placeholder,
  value,
  disabled,
  testID,
  field,
  onChange,
}: {
  id: string;
  label: string;
  hint: string;
  placeholder: string;
  value: string;
  disabled: boolean;
  testID: string;
  field: keyof ChiefMemoryDraft;
  onChange: ChiefMemoryFieldChange;
}): ReactElement {
  const handleChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      onChange(field, event.target.value);
    },
    [field, onChange],
  );
  return (
    <Item variant="outline">
      <Field orientation="horizontal">
        <FieldContent>
          <FieldLabel htmlFor={id}>{label}</FieldLabel>
          <FieldDescription>{hint}</FieldDescription>
        </FieldContent>
        <Input
          id={id}
          value={value}
          onChange={handleChange}
          disabled={disabled}
          placeholder={placeholder}
          className="w-56"
          data-testid={testID}
        />
      </Field>
    </Item>
  );
}

export function ChiefMemorySection({ serverId }: { serverId: string }): ReactElement {
  const { t } = useTranslation();
  const fieldId = useId();
  const { config, isLoading: isConfigLoading, patchConfig } = useDaemonConfig(serverId);
  const {
    status: chiefStatus,
    isLoading: isChiefStatusLoading,
    error: chiefStatusError,
    refresh: refreshChiefStatus,
  } = useChiefStatus({ serverId, enabled: true });

  const persistedDraft = useMemo(
    () => buildChiefMemoryDraft(config?.chief, chiefStatus?.timezoneMode),
    [config?.chief, chiefStatus?.timezoneMode],
  );
  const { draft, validation, isDirty, saveError, setSaveError, updateField, reset } =
    useChiefMemoryForm(persistedDraft, t);
  const [isSaving, setIsSaving] = useState(false);

  const handleSave = useCallback(async () => {
    const chiefPatch = buildChiefMemoryPatch(draft);
    if (!chiefPatch || isSaving || validation.hasErrors) {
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
  }, [draft, isSaving, patchConfig, refreshChiefStatus, setSaveError, validation.hasErrors]);

  const handleSaveClick = useCallback(() => {
    void handleSave();
  }, [handleSave]);

  // Neither a config nor a status may render as an empty value: until both have arrived the card
  // has nothing real to show.
  if (isConfigLoading || !config || isChiefStatusLoading) {
    return <ChiefMemoryLoading />;
  }
  if (!chiefStatus) {
    return chiefStatusError ? (
      <ChiefMemoryStatusError message={chiefStatusError} />
    ) : (
      <ChiefMemoryLoading />
    );
  }

  const saveLabel = isSaving
    ? t("settings.host.chiefMemory.actions.saving")
    : t("settings.host.chiefMemory.actions.save");

  return (
    <SettingsSection
      title={t("settings.host.chiefMemory.sectionTitle")}
      info={t("settings.host.chiefMemory.sectionHint")}
      testID="chief-memory-section"
    >
      {chiefStatusError ? (
        <ChiefMemoryAlert
          testID="chief-memory-status-error"
          title={t("settings.host.chiefMemory.errors.statusTitle")}
          message={chiefStatusError}
        />
      ) : null}
      <SettingsCard testID="chief-memory-card">
        <ChiefMemoryIdleWindowField
          id={`${fieldId}-idle-window`}
          errorId={`${fieldId}-idle-window-error`}
          value={draft.idleWindowMinutes}
          error={validation.idleWindowError}
          disabled={isSaving}
          onChange={updateField}
        />
        <ChiefMemoryTimezoneField
          timezoneId={`${fieldId}-timezone`}
          timezoneErrorId={`${fieldId}-timezone-error`}
          mode={draft.timezoneMode}
          timezone={draft.timezone}
          error={validation.timezoneError}
          status={chiefStatus}
          disabled={isSaving}
          onChange={updateField}
        />
        <ChiefMemoryTextField
          id={`${fieldId}-dream-cron`}
          label={t("settings.host.chiefMemory.dreamCron.title")}
          hint={t("settings.host.chiefMemory.dreamCron.hint")}
          placeholder={t("settings.host.chiefMemory.dreamCron.placeholder")}
          value={draft.dreamCron}
          disabled={isSaving}
          testID="chief-memory-dream-cron-input"
          field="dreamCron"
          onChange={updateField}
        />
        <ChiefMemoryTextField
          id={`${fieldId}-dream-model-override`}
          label={t("settings.host.chiefMemory.dreamModelOverride.title")}
          hint={t("settings.host.chiefMemory.dreamModelOverride.hint")}
          placeholder={t("settings.host.chiefMemory.dreamModelOverride.placeholder")}
          value={draft.dreamModelOverride}
          disabled={isSaving}
          testID="chief-memory-dream-model-override-input"
          field="dreamModelOverride"
          onChange={updateField}
        />
      </SettingsCard>

      {saveError ? (
        <ChiefMemoryAlert
          testID="chief-memory-save-error"
          title={t("settings.host.chiefMemory.errors.saveTitle")}
          message={saveError}
        />
      ) : null}

      <div className="flex items-center justify-end gap-2">
        <Button
          variant="outline"
          size="sm"
          type="button"
          disabled={!isDirty || isSaving}
          onClick={reset}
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
          {saveLabel}
        </Button>
      </div>
    </SettingsSection>
  );
}
