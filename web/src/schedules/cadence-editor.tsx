// Port of archive/expo-app:packages/app/src/components/schedules/cadence-editor.tsx: the cadence field of the schedule form; DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/schedules.py; edit it directly.
import {
  useCallback,
  useMemo,
  useReducer,
  useState,
  type ReactNode,
  type ChangeEvent,
} from "react";
import { useTranslation } from "react-i18next";
import type { ScheduleCadence } from "@/protocol/schedule/types";
import { CRON_NUMERIC_STEP_HINT } from "@/protocol/schedule/cron-expression";
import { SelectField, type SelectFieldOption } from "@/widgets/select-field";
import {
  CADENCE_PRESET_OPTIONS,
  resolveCadenceDisplay,
  resolveCronPresetId,
} from "@/schedules/schedule-cadence-options";
import { getDeviceTimeZone } from "@/lib/device-timezone";
import { describeCron, validateCron } from "@/schedules/schedule-format";
import { Input } from "@/ui/input";
import { Field, FieldLabel } from "@/ui/field";

type CronCadence = Extract<ScheduleCadence, { type: "cron" }>;

export interface CadenceEditorProps {
  value: ScheduleCadence;
  onChange: (next: ScheduleCadence) => void;
  error?: string;
}

function presetOptions(): SelectFieldOption<string>[] {
  return CADENCE_PRESET_OPTIONS.map((option) => ({
    id: option.id,
    value: option.id,
    label: option.label,
    testID: `schedule-cadence-preset-${option.id}`,
  }));
}

function getCronPreview(expression: string, timezone: string, error: string | null): string | null {
  if (error || !expression) {
    return null;
  }
  return describeCron({ type: "cron", expression, timezone }) ?? expression;
}

function buildCronCadence(expression: string, timezone: string): CronCadence {
  return { type: "cron", expression, timezone };
}

export function CadenceEditor({ value, onChange, error }: CadenceEditorProps) {
  const { t, i18n } = useTranslation();
  const deviceTimeZone = useMemo(getDeviceTimeZone, []);
  const [cronText, setCronText] = useState(() => (value.type === "cron" ? value.expression : ""));
  const [fieldResetKey, bumpFieldResetKey] = useReducer((key: number) => key + 1, 0);
  let cronTimeZone = deviceTimeZone;
  let selectedPresetId: string | null = null;
  let placeholder = t("agentHeartbeats.expression");
  if (value.type === "cron") {
    cronTimeZone = value.timezone ?? deviceTimeZone;
    selectedPresetId = resolveCronPresetId(value);
    placeholder = "0 9 * * *";
  }
  const trimmedCron = cronText.trim();
  let effectiveError = error ?? null;
  if (effectiveError === null && trimmedCron) effectiveError = validateCron(trimmedCron);
  const preview = getCronPreview(trimmedCron, cronTimeZone, effectiveError);
  const selectedPresetDisplay = resolveCadenceDisplay(value);

  const handlePresetChange = useCallback(
    (presetId: string) => {
      const preset = CADENCE_PRESET_OPTIONS.find((option) => option.id === presetId);
      if (!preset) {
        return;
      }
      setCronText(preset.expression);
      bumpFieldResetKey();
      onChange(buildCronCadence(preset.expression, cronTimeZone));
    },
    [cronTimeZone, onChange],
  );

  const handleCronChange = useCallback(
    (text: string) => {
      setCronText(text);
      onChange(buildCronCadence(text.trim(), cronTimeZone));
    },
    [cronTimeZone, onChange],
  );
  const handleCronInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => handleCronChange(event.target.value),
    [handleCronChange],
  );

  let feedback: ReactNode = null;
  if (effectiveError) {
    let message = effectiveError;
    const localized = i18n.language === "zh-CN";
    const numericStep = effectiveError.endsWith(CRON_NUMERIC_STEP_HINT);
    if (localized && numericStep) {
      message = t("agentHeartbeats.numericStep");
    } else if (localized) {
      const key = trimmedCron ? "agentHeartbeats.invalid" : "agentHeartbeats.required";
      message = t(key);
    }
    feedback = (
      <span role="alert" className="text-xs text-destructive">
        {message}
      </span>
    );
  } else if (preview) {
    feedback = <span className="text-xs leading-[normal] text-muted-foreground">{preview}</span>;
  }

  return (
    <Field>
      <FieldLabel>{t("agentHeartbeats.cadence")}</FieldLabel>
      <div className="flex flex-col gap-3">
        <SelectField
          label={t("agentHeartbeats.cadence")}
          value={selectedPresetId === "custom" ? null : selectedPresetId}
          selectedDisplay={selectedPresetDisplay}
          options={presetOptions()}
          onChange={handlePresetChange}
          placeholder={t("agentHeartbeats.select")}
          emptyText={t("agentHeartbeats.empty")}
          searchable={false}
          title={t("agentHeartbeats.cadence")}
          triggerTestID="schedule-cadence-preset-trigger"
          field={false}
        />

        <Input
          data-testid="cadence-cron-expression"
          aria-label={t("agentHeartbeats.expression")}
          defaultValue={cronText}
          key={`cadence-cron-${fieldResetKey}`}
          onChange={handleCronInput}
          placeholder={placeholder}
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
        />
        {feedback}
      </div>
    </Field>
  );
}
