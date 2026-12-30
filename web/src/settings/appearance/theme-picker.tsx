import { Check } from "lucide-react";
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
import { Item } from "@/ui/item";

function ThemePreview({ colors }: Pick<Theme, "colors">) {
  const style = useMemo(
    () =>
      ({
        "--preview-content": colors.surface0,
        "--preview-sidebar": colors.surfaceSidebar,
        "--preview-raised": colors.surface2,
        "--preview-text": colors.foreground,
        "--preview-muted-text": colors.foregroundMuted,
        "--preview-accent": colors.accent,
      }) as CSSProperties,
    [colors],
  );
  return (
    <span
      className="absolute inset-0 grid grid-cols-[1fr_2fr] bg-(--preview-content)"
      data-testid="theme-preview"
      style={style}
    >
      <span className="flex flex-col gap-1 bg-(--preview-sidebar) p-1.5">
        <span className="h-1 w-3/4 rounded-full bg-(--preview-text)" />
        <span className="h-1 rounded-full bg-(--preview-raised)" />
        <span className="h-0.5 w-2/3 rounded-full bg-(--preview-muted-text)" />
      </span>
      <span className="flex flex-col gap-1 p-1.5">
        <span className="h-0.5 w-3/5 rounded-full bg-(--preview-muted-text)" />
        <span className="mt-auto h-1.5 w-3/5 self-end rounded-full bg-(--preview-accent)" />
        <span className="h-1.5 w-full rounded-sm bg-(--preview-raised)" />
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
      const selected = THEME_OPTIONS.find((option) => option.name === name);
      if (selected) onChange(selected.name);
    },
    [onChange],
  );
  return (
    <RadioGroup.Root
      aria-label={t("settings.appearance.theme.title")}
      className="grid grid-cols-3 gap-2 md:grid-cols-5"
      value={value}
      loop
      onValueChange={selectTheme}
    >
      {THEME_OPTIONS.map((option) => (
        <Item
          key={option.name}
          asChild
          variant="outline"
          size="xs"
          className="min-w-0 cursor-pointer flex-col flex-nowrap items-stretch gap-1.5 text-start hover:bg-muted data-[state=checked]:border-foreground data-[state=checked]:bg-muted"
        >
          <RadioGroup.Item value={option.name}>
            <span
              aria-hidden="true"
              className="relative block aspect-video overflow-hidden rounded-md border"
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
            <span className="flex items-start gap-1 text-xs leading-tight">
              <span className="min-w-0 flex-1 wrap-anywhere">
                {t(`settings.appearance.theme.options.${option.name}`)}
              </span>
              <RadioGroup.Indicator className="shrink-0">
                <Check aria-hidden="true" className="size-3" />
              </RadioGroup.Indicator>
            </span>
          </RadioGroup.Item>
        </Item>
      ))}
    </RadioGroup.Root>
  );
}
