import { useCallback, useMemo, type CSSProperties } from "react";
import { RadioGroup } from "radix-ui";
import { useTranslation } from "react-i18next";
import {
  darkTheme,
  lightTheme,
  THEME_OPTIONS,
  type Theme,
  type ThemePreference,
} from "@/styles/theme";

// System leads the picker because it is the default (matching PASEO's resolveThemeCatalog):
// Row 1: System, Light, Dark, Zinc, Midnight
// Row 2: Claude, Ghostty, Nikus, Pure black
export const THEME_PICKER_OPTIONS = [
  ...THEME_OPTIONS.filter((option) => option.name === "auto"),
  ...THEME_OPTIONS.filter((option) => option.name !== "auto"),
] as const;

function ThemePreview({ colors }: Pick<Theme, "colors">) {
  const style = useMemo(
    () =>
      ({
        "--preview-content": colors.surface0,
        "--preview-sidebar": colors.surfaceSidebar,
        "--preview-text": colors.foreground,
        "--preview-muted-text": colors.foregroundMuted,
        "--preview-accent": colors.accent,
      }) as CSSProperties,
    [colors],
  );
  return (
    <span
      className="absolute inset-0 grid grid-cols-[24px_1fr] bg-(--preview-content)"
      data-testid="theme-preview"
      style={style}
    >
      <span className="flex flex-col gap-[3px] bg-(--preview-sidebar) px-1 py-[5px]">
        <span className="h-[3px] rounded-full bg-(--preview-muted-text)" />
        <span className="h-[3px] w-3/5 rounded-full bg-(--preview-muted-text)" />
        <span className="h-[3px] w-4/5 rounded-full bg-(--preview-muted-text)" />
      </span>
      <span className="flex flex-col gap-[3px] p-[5px]">
        <span className="h-1 w-[55%] rounded-full bg-(--preview-text)" />
        <span className="h-[3px] w-[90%] rounded-full bg-(--preview-muted-text)" />
        <span className="h-[3px] w-[65%] rounded-full bg-(--preview-muted-text)" />
        <span className="mt-auto h-[7px] w-[45%] self-end rounded-full bg-(--preview-accent)" />
      </span>
    </span>
  );
}

export function ThemePicker({
  value,
  onChange,
}: {
  value: ThemePreference;
  onChange: (value: ThemePreference) => void;
}) {
  const { t } = useTranslation();
  const selectTheme = useCallback(
    (name: string) => {
      const selected = THEME_PICKER_OPTIONS.find((option) => option.name === name);
      if (selected) onChange(selected.name);
    },
    [onChange],
  );
  return (
    <div
      className="overflow-hidden rounded-lg border border-border bg-card p-3"
      data-testid="theme-picker-card"
    >
      <RadioGroup.Root
        aria-label={t("settings.appearance.theme.title")}
        className="grid grid-cols-3 gap-2 md:grid-cols-5"
        value={value}
        loop
        onValueChange={selectTheme}
      >
        {THEME_PICKER_OPTIONS.map((option) => (
          <RadioGroup.Item
            key={option.name}
            value={option.name}
            className="flex min-w-0 cursor-pointer flex-col gap-1 rounded-lg border-2 border-transparent p-1 text-start outline-none transition-colors hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring data-[state=checked]:border-primary"
          >
            <span
              aria-hidden="true"
              className="relative block aspect-video overflow-hidden rounded-md border border-border"
            >
              {"theme" in option ? (
                <ThemePreview colors={option.theme.colors} />
              ) : (
                <>
                  <ThemePreview colors={lightTheme.colors} />
                  <span className="absolute inset-0 [clip-path:inset(0_0_0_50%)]">
                    <ThemePreview colors={darkTheme.colors} />
                  </span>
                </>
              )}
            </span>
            <span className="flex items-start gap-1 px-1 text-xs leading-tight text-foreground">
              <span className="min-w-0 flex-1 wrap-anywhere">
                {t(`settings.appearance.theme.options.${option.name}`)}
              </span>
            </span>
          </RadioGroup.Item>
        ))}
      </RadioGroup.Root>
    </div>
  );
}
