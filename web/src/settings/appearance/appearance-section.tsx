// Port of archive/expo-app:packages/app/src/screens/settings/appearance/appearance-section.tsx: theme, terminal scheme, detail level, fonts, syntax theme. Same logic, DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/appearance-section.py; edit it directly.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { cn } from "cn";
import { APP_SETTINGS_QUERY_KEY, CONTENT_WIDTHS } from "@/hooks/use-settings/storage";
import { ToggleGroup, ToggleGroupItem } from "@/ui/toggle-group";
import { Button } from "@/ui/button";
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
  type FocusEvent,
} from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { ChevronDown, Monitor, Moon, Sun } from "lucide-react";
import { SYNTAX_THEME_OPTIONS } from "@/highlight/themes";
import type { SyntaxThemeId, SyntaxThemeOption } from "@/highlight/themes";
import { SettingsCard, SettingsRow, SettingsSwitch } from "@/components/settings";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import {
  MAX_CODE_FONT_SIZE,
  MAX_CONTENT_FONT_SIZE,
  MAX_UI_BASE_FONT_SIZE,
  MIN_CODE_FONT_SIZE,
  MIN_CONTENT_FONT_SIZE,
  MIN_UI_BASE_FONT_SIZE,
  parseClampedFontSize,
  sanitizeFontFamily,
  useAppSettings,
  type AppSettings,
  TIMELINE_DETAIL_LEVELS,
  type TimelineDetailLevel,
} from "@/hooks/use-settings";
import {
  DEFAULT_MONO_FONT_STACK,
  DEFAULT_UI_FONT_STACK,
  ICON_SIZE,
  THEME_OPTIONS,
  THEME_SWATCHES,
  type Theme,
} from "@/styles/theme";
import { AppearancePreview } from "@/settings/appearance/appearance-preview";
import type { CSSProperties } from "react";
import { withTheme } from "@/app/theme-object";
import { Input } from "@/ui/input";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";

function selectOnFocus(event: FocusEvent<HTMLInputElement>): void {
  event.currentTarget.select();
}

// ---------------------------------------------------------------------------
// Theme-reactive leaf icons (withTheme + themeProps color mapping). Icon sizes read the static ICON_SIZE token; the appearance
// feature does not scale icons.
// ---------------------------------------------------------------------------

const ThemedSun = withTheme(Sun);
const ThemedMoon = withTheme(Moon);
const ThemedMonitor = withTheme(Monitor);
const ThemedChevronDown = withTheme(ChevronDown);

const mutedColorMapping = (theme: Theme) => ({ color: theme.colors.foregroundMuted });

type BuiltInThemePreference = AppSettings["theme"];

function getThemeLabel(t: TFunction, value: BuiltInThemePreference): string {
  return t(`settings.appearance.theme.options.${value}`);
}

// Platform default stacks can be the bare native tokens ("normal"/"monospace");
// those read as a bug, so show a human label in the placeholder instead.
const BARE_DEFAULT_STACKS: ReadonlySet<string> = new Set(["normal", "monospace"]);

function resolveDefaultStackPlaceholder(t: TFunction, stack: string): string {
  return BARE_DEFAULT_STACKS.has(stack) ? t("settings.appearance.fonts.systemDefault") : stack;
}

// Local size string (digits only) -> preview override number. Empty/invalid
// yields undefined so the preview falls back to the committed theme value.
function sizeDraftToOverride(value: string): number | undefined {
  if (value.length === 0) return undefined;
  const parsed = Number.parseInt(value, 10);
  return Number.isFinite(parsed) ? parsed : undefined;
}

// ---------------------------------------------------------------------------
// Theme picker
// ---------------------------------------------------------------------------

interface ThemeLeadingProps {
  themeValue: BuiltInThemePreference;
}

function ThemeLeading({ themeValue }: ThemeLeadingProps) {
  switch (themeValue) {
    case "light":
      return <ThemedSun size={ICON_SIZE.md} themeProps={mutedColorMapping} />;
    case "dark":
      return <ThemedMoon size={ICON_SIZE.md} themeProps={mutedColorMapping} />;
    case "auto":
      return <ThemedMonitor size={ICON_SIZE.md} themeProps={mutedColorMapping} />;
    default:
      return <ThemeSwatch color={THEME_SWATCHES[themeValue]} />;
  }
}

interface ThemeSwatchProps {
  color: string;
}

function ThemeSwatch({ color }: ThemeSwatchProps) {
  const swatchStyle = useMemo<CSSProperties>(() => ({ backgroundColor: color }), [color]);
  return <span className="size-4 shrink-0 rounded-full border" style={swatchStyle} />;
}

interface ThemeMenuItemProps {
  themeValue: BuiltInThemePreference;
  selected: boolean;
  onChange: (theme: BuiltInThemePreference) => void;
}

function ThemeMenuItem({ themeValue, selected, onChange }: ThemeMenuItemProps) {
  const { t } = useTranslation();
  const handleSelect = useCallback(() => {
    onChange(themeValue);
  }, [onChange, themeValue]);
  const leading = useMemo(() => <ThemeLeading themeValue={themeValue} />, [themeValue]);
  return (
    <DropdownMenuCheckboxItem checked={selected} onSelect={handleSelect}>
      {leading}
      {getThemeLabel(t, themeValue)}
    </DropdownMenuCheckboxItem>
  );
}

interface ThemeRowProps {
  value: AppSettings["theme"];
  onChange: (theme: BuiltInThemePreference) => void;
}

function ThemeRow({ value, onChange }: ThemeRowProps) {
  const { t } = useTranslation();
  const selectedLabel = getThemeLabel(t, value);
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{t("settings.appearance.theme.title")}</ItemTitle>
      </ItemContent>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            aria-label={t("settings.appearance.theme.accessibilityLabel", {
              value: selectedLabel,
            })}
          >
            <ThemeLeading themeValue={value} />
            <span className="text-sm leading-[normal] text-foreground">{selectedLabel}</span>
            <ThemedChevronDown size={ICON_SIZE.sm} themeProps={mutedColorMapping} />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side="bottom"
          align="end"
          className="w-[200px]"
          onCloseAutoFocus={keepFocusElsewhere}
        >
          {THEME_OPTIONS.map((option, index) => {
            const previousOption = THEME_OPTIONS[index - 1];
            return (
              <Fragment key={option.name}>
                {previousOption && previousOption.group !== option.group ? (
                  <DropdownMenuSeparator />
                ) : null}
                <ThemeMenuItem
                  themeValue={option.name}
                  selected={value === option.name}
                  onChange={onChange}
                />
              </Fragment>
            );
          })}
        </DropdownMenuContent>
      </DropdownMenu>
    </Item>
  );
}

// ---------------------------------------------------------------------------
// Terminal appearance picker — the terminal's scheme, independent of the app
// theme.
// ---------------------------------------------------------------------------

type TerminalAppearance = AppSettings["terminalAppearance"];

const TERMINAL_APPEARANCE_OPTIONS: readonly TerminalAppearance[] = ["match", "dark", "light"];

function getTerminalAppearanceLabel(t: TFunction, value: TerminalAppearance): string {
  return t(`settings.appearance.terminal.options.${value}`);
}

function TerminalAppearanceLeading({ value }: { value: TerminalAppearance }) {
  switch (value) {
    case "dark":
      return <ThemedMoon size={ICON_SIZE.md} themeProps={mutedColorMapping} />;
    case "light":
      return <ThemedSun size={ICON_SIZE.md} themeProps={mutedColorMapping} />;
    case "match":
      return <ThemedMonitor size={ICON_SIZE.md} themeProps={mutedColorMapping} />;
  }
}

interface TerminalAppearanceMenuItemProps {
  value: TerminalAppearance;
  selected: boolean;
  onChange: (value: TerminalAppearance) => void;
}

function TerminalAppearanceMenuItem({
  value,
  selected,
  onChange,
}: TerminalAppearanceMenuItemProps) {
  const { t } = useTranslation();
  const handleSelect = useCallback(() => onChange(value), [onChange, value]);
  const leading = useMemo(() => <TerminalAppearanceLeading value={value} />, [value]);
  return (
    <DropdownMenuCheckboxItem checked={selected} onSelect={handleSelect}>
      {leading}
      {getTerminalAppearanceLabel(t, value)}
    </DropdownMenuCheckboxItem>
  );
}

interface TerminalAppearanceRowProps {
  value: TerminalAppearance;
  onChange: (value: TerminalAppearance) => void;
}

function TerminalAppearanceRow({ value, onChange }: TerminalAppearanceRowProps) {
  const { t } = useTranslation();
  const selectedLabel = getTerminalAppearanceLabel(t, value);
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{t("settings.appearance.terminal.title")}</ItemTitle>
        <ItemDescription>{t("settings.appearance.terminal.hint")}</ItemDescription>
      </ItemContent>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            aria-label={t("settings.appearance.terminal.accessibilityLabel", {
              value: selectedLabel,
            })}
          >
            <TerminalAppearanceLeading value={value} />
            <span className="text-sm leading-[normal] text-foreground">{selectedLabel}</span>
            <ThemedChevronDown size={ICON_SIZE.sm} themeProps={mutedColorMapping} />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side="bottom"
          align="end"
          className="w-[200px]"
          onCloseAutoFocus={keepFocusElsewhere}
        >
          {TERMINAL_APPEARANCE_OPTIONS.map((option) => (
            <TerminalAppearanceMenuItem
              key={option}
              value={option}
              selected={value === option}
              onChange={onChange}
            />
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </Item>
  );
}

interface ChatOutlineRowProps {
  value: boolean;
  onChange: (value: boolean) => void;
}

function ChatOutlineRow({ value, onChange }: ChatOutlineRowProps) {
  const { t } = useTranslation();
  return (
    <SettingsSwitch
      label={t("settings.appearance.chatOutline.title")}
      hint={t("settings.appearance.chatOutline.description")}
      value={value}
      onValueChange={onChange}
    />
  );
}

function getTimelineDetailLevelLabel(t: TFunction, value: TimelineDetailLevel): string {
  return t(`settings.general.timelineDetail.options.${value}`);
}

interface TimelineDetailMenuItemProps {
  value: TimelineDetailLevel;
  selected: boolean;
  onChange: (value: TimelineDetailLevel) => void;
}

function TimelineDetailMenuItem({ value, selected, onChange }: TimelineDetailMenuItemProps) {
  const { t } = useTranslation();
  const handleSelect = useCallback(() => onChange(value), [onChange, value]);
  return (
    <DropdownMenuCheckboxItem checked={selected} onSelect={handleSelect}>
      {getTimelineDetailLevelLabel(t, value)}
    </DropdownMenuCheckboxItem>
  );
}

function ContentWidthRow() {
  const { t } = useTranslation();
  const { settings, updateSettings } = useAppSettings();
  const queryClient = useQueryClient();
  const { mutate, isPending, isError } = useMutation({
    networkMode: "always",
    mutationFn: (contentWidth: AppSettings["contentWidth"]) => updateSettings({ contentWidth }),
    onError: () => queryClient.invalidateQueries({ queryKey: APP_SETTINGS_QUERY_KEY }),
  });
  const changeWidth = useCallback(
    (value: string) => {
      const contentWidth = CONTENT_WIDTHS.find((width) => width === value);
      if (contentWidth) mutate(contentWidth);
    },
    [mutate],
  );
  const options = CONTENT_WIDTHS.map((width) => (
    <ToggleGroupItem key={width} value={width}>
      {t(`settings.appearance.layout.${width}`)}
    </ToggleGroupItem>
  ));
  const label = t("settings.appearance.layout.contentWidth");
  // Both messages share a grid cell so switching to the error cannot move the controls.
  const hint = useMemo(
    () => (
      <div className="grid text-sm">
        <span className={cn("col-start-1 row-start-1", isError && "invisible")}>
          {t("settings.appearance.layout.hint")}
        </span>
        <span
          role="alert"
          className={cn("col-start-1 row-start-1 text-destructive", !isError && "invisible")}
        >
          {t("settings.appearance.layout.saveFailed")}
        </span>
      </div>
    ),
    [isError, t],
  );
  return (
    <SettingsRow label={label} hint={hint}>
      <ToggleGroup
        type="single"
        variant="outline"
        size="sm"
        spacing={0}
        aria-label={label}
        aria-busy={isPending}
        disabled={isPending}
        value={settings.contentWidth}
        onValueChange={changeWidth}
      >
        {options}
      </ToggleGroup>
    </SettingsRow>
  );
}

interface TimelineDetailRowProps {
  value: TimelineDetailLevel;
  onChange: (value: TimelineDetailLevel) => void;
}

function TimelineDetailRow({ value, onChange }: TimelineDetailRowProps) {
  const { t } = useTranslation();
  const selectedLabel = getTimelineDetailLevelLabel(t, value);
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{t("settings.general.timelineDetail.label")}</ItemTitle>
        <ItemDescription>{t("settings.general.timelineDetail.description")}</ItemDescription>
      </ItemContent>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            aria-label={t("settings.general.timelineDetail.accessibilityLabel", {
              value: selectedLabel,
            })}
          >
            <span className="text-sm leading-[normal] text-foreground">{selectedLabel}</span>
            <ThemedChevronDown size={ICON_SIZE.sm} themeProps={mutedColorMapping} />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side="bottom"
          align="end"
          className="w-[200px]"
          onCloseAutoFocus={keepFocusElsewhere}
        >
          {TIMELINE_DETAIL_LEVELS.map((option) => (
            <TimelineDetailMenuItem
              key={option}
              value={option}
              selected={value === option}
              onChange={onChange}
            />
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </Item>
  );
}

// ---------------------------------------------------------------------------
// Fonts: family text fields + numeric size fields (commit on blur/submit)
// ---------------------------------------------------------------------------

interface FontFamilyRowProps {
  title: string;
  hint: string;
  accessibilityLabel: string;
  placeholder: string;
  value: string;
  draft: string;
  onChangeDraft: (value: string) => void;
  onCommit: (value: string) => void;
}

function FontFamilyRow({
  title,
  hint,
  accessibilityLabel,
  placeholder,
  value,
  draft,
  onChangeDraft,
  onCommit,
}: FontFamilyRowProps) {
  const handleChangeDraftInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onChangeDraft(event.target.value),
    [onChangeDraft],
  );
  const handleCommit = useCallback(() => {
    onCommit(draft);
  }, [draft, onCommit]);
  const handleCommitEnter = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.nativeEvent.isComposing) handleCommit();
    },
    [handleCommit],
  );

  // Resync from the committed value when it changes elsewhere.
  useEffect(() => {
    onChangeDraft(value);
  }, [onChangeDraft, value]);

  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{title}</ItemTitle>
        <ItemDescription>{hint}</ItemDescription>
      </ItemContent>
      <Input
        defaultValue={draft}
        onChange={handleChangeDraftInput}
        onBlur={handleCommit}
        onKeyDown={handleCommitEnter}
        placeholder={placeholder}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        className="max-w-[380px] shrink grow text-left text-xs"
        aria-label={accessibilityLabel}
      />
    </Item>
  );
}

interface FontSizeRowProps {
  title: string;
  hint: string;
  accessibilityLabel: string;
  draft: string;
  onChangeDraft: (value: string) => void;
  onCommit: () => void;
}

function FontSizeRow({
  title,
  hint,
  accessibilityLabel,
  draft,
  onChangeDraft,
  onCommit,
}: FontSizeRowProps) {
  const handleCommitEnter2 = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.nativeEvent.isComposing) onCommit();
    },
    [onCommit],
  );
  const handleChangeDraftInput2 = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => onChangeDraft(event.target.value),
    [onChangeDraft],
  );
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{title}</ItemTitle>
        <ItemDescription>{hint}</ItemDescription>
      </ItemContent>
      <div className="flex flex-row items-center gap-2">
        <Input
          defaultValue={draft}
          onChange={handleChangeDraftInput2}
          onBlur={onCommit}
          onKeyDown={handleCommitEnter2}
          inputMode="numeric"
          onFocus={selectOnFocus}
          className="w-16 text-right"
          aria-label={accessibilityLabel}
        />
        <span className="text-sm text-muted-foreground">px</span>
      </div>
    </Item>
  );
}

// ---------------------------------------------------------------------------
// Syntax highlight theme picker (commits immediately)
// ---------------------------------------------------------------------------

function syntaxLabelForId(id: SyntaxThemeId): string {
  const option = SYNTAX_THEME_OPTIONS.find((entry) => entry.id === id);
  return option ? option.label : id;
}

interface SyntaxMenuItemProps {
  option: SyntaxThemeOption;
  selected: boolean;
  onChange: (id: SyntaxThemeId) => void;
}

function SyntaxMenuItem({ option, selected, onChange }: SyntaxMenuItemProps) {
  const handleSelect = useCallback(() => {
    onChange(option.id);
  }, [onChange, option.id]);
  return (
    <DropdownMenuCheckboxItem checked={selected} onSelect={handleSelect}>
      {option.label}
    </DropdownMenuCheckboxItem>
  );
}

interface SyntaxRowProps {
  value: SyntaxThemeId;
  onChange: (id: SyntaxThemeId) => void;
}

function SyntaxRow({ value, onChange }: SyntaxRowProps) {
  const { t } = useTranslation();
  const selectedLabel = syntaxLabelForId(value);
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{t("settings.appearance.syntax.highlightTheme")}</ItemTitle>
        <ItemDescription>{t("settings.appearance.syntax.highlightThemeHint")}</ItemDescription>
      </ItemContent>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            aria-label={t("settings.appearance.syntax.highlightThemeAccessibility", {
              value: selectedLabel,
            })}
          >
            <span className="text-sm leading-[normal] text-foreground">{selectedLabel}</span>
            <ThemedChevronDown size={ICON_SIZE.sm} themeProps={mutedColorMapping} />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side="bottom"
          align="end"
          className="w-[200px]"
          onCloseAutoFocus={keepFocusElsewhere}
        >
          {SYNTAX_THEME_OPTIONS.map((option) => (
            <SyntaxMenuItem
              key={option.id}
              option={option}
              selected={value === option.id}
              onChange={onChange}
            />
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </Item>
  );
}

export function ChatSection() {
  const { t } = useTranslation();
  const { settings, updateSettings } = useAppSettings();

  const handleTimelineDetailLevelChange = useCallback(
    (timelineDetailLevel: TimelineDetailLevel) => {
      void updateSettings({ timelineDetailLevel });
    },
    [updateSettings],
  );

  const handleChatOutlineChange = useCallback(
    (chatOutlineEnabled: boolean) => {
      void updateSettings({ chatOutlineEnabled });
    },
    [updateSettings],
  );

  return (
    <SettingsSection title={t("settings.appearance.detailLevel.title")}>
      <SettingsCard>
        <TimelineDetailRow
          value={settings.timelineDetailLevel}
          onChange={handleTimelineDetailLevelChange}
        />
        <ChatOutlineRow value={settings.chatOutlineEnabled} onChange={handleChatOutlineChange} />
      </SettingsCard>
    </SettingsSection>
  );
}

// ---------------------------------------------------------------------------
// Page
// ---------------------------------------------------------------------------

export function AppearanceSection() {
  const { t } = useTranslation();
  const { settings, updateSettings } = useAppSettings();
  const uiFontPlaceholder = resolveDefaultStackPlaceholder(t, DEFAULT_UI_FONT_STACK);
  const monoFontPlaceholder = resolveDefaultStackPlaceholder(t, DEFAULT_MONO_FONT_STACK);

  const [uiFontDraft, setUiFontDraft] = useState(settings.uiFontFamily);
  const [monoFontDraft, setMonoFontDraft] = useState(settings.monoFontFamily);
  const [uiBaseSizeDraft, setUiBaseSizeDraft] = useState(String(settings.uiBaseFontSize));
  const [contentSizeDraft, setContentSizeDraft] = useState(String(settings.contentFontSize));
  const [codeSizeDraft, setCodeSizeDraft] = useState(String(settings.codeFontSize));

  // Resync numeric drafts when the committed value changes elsewhere.
  useEffect(() => {
    setUiBaseSizeDraft(String(settings.uiBaseFontSize));
  }, [settings.uiBaseFontSize]);
  useEffect(() => {
    setContentSizeDraft(String(settings.contentFontSize));
  }, [settings.contentFontSize]);
  useEffect(() => {
    setCodeSizeDraft(String(settings.codeFontSize));
  }, [settings.codeFontSize]);

  const handleThemeChange = useCallback(
    (theme: BuiltInThemePreference) => {
      void updateSettings({ theme });
    },
    [updateSettings],
  );

  const handleTerminalAppearanceChange = useCallback(
    (terminalAppearance: AppSettings["terminalAppearance"]) => {
      void updateSettings({ terminalAppearance });
    },
    [updateSettings],
  );

  const handleSyntaxThemeChange = useCallback(
    (syntaxTheme: SyntaxThemeId) => {
      void updateSettings({ syntaxTheme });
    },
    [updateSettings],
  );

  const commitUiFontFamily = useCallback(
    (value: string) => {
      const sanitized = sanitizeFontFamily(value);
      if (sanitized === null) {
        setUiFontDraft(settings.uiFontFamily);
        return;
      }
      setUiFontDraft(sanitized);
      if (sanitized !== settings.uiFontFamily) {
        void updateSettings({ uiFontFamily: sanitized });
      }
    },
    [settings.uiFontFamily, updateSettings],
  );

  const commitMonoFontFamily = useCallback(
    (value: string) => {
      const sanitized = sanitizeFontFamily(value);
      if (sanitized === null) {
        setMonoFontDraft(settings.monoFontFamily);
        return;
      }
      setMonoFontDraft(sanitized);
      if (sanitized !== settings.monoFontFamily) {
        void updateSettings({ monoFontFamily: sanitized });
      }
    },
    [settings.monoFontFamily, updateSettings],
  );

  const handleUiBaseSizeChange = useCallback((value: string) => {
    setUiBaseSizeDraft(value.replace(/[^\d]/g, ""));
  }, []);

  const handleCodeSizeChange = useCallback((value: string) => {
    setCodeSizeDraft(value.replace(/[^\d]/g, ""));
  }, []);

  const handleContentSizeChange = useCallback((value: string) => {
    setContentSizeDraft(value.replace(/[^\d]/g, ""));
  }, []);

  const commitUiBaseSize = useCallback(() => {
    const parsed = parseClampedFontSize(uiBaseSizeDraft, {
      min: MIN_UI_BASE_FONT_SIZE,
      max: MAX_UI_BASE_FONT_SIZE,
    });
    const next = parsed ?? settings.uiBaseFontSize;
    setUiBaseSizeDraft(String(next));
    if (next !== settings.uiBaseFontSize) {
      void updateSettings({ uiBaseFontSize: next });
    }
  }, [settings.uiBaseFontSize, uiBaseSizeDraft, updateSettings]);

  const commitCodeSize = useCallback(() => {
    const parsed = parseClampedFontSize(codeSizeDraft, {
      min: MIN_CODE_FONT_SIZE,
      max: MAX_CODE_FONT_SIZE,
    });
    const next = parsed ?? settings.codeFontSize;
    setCodeSizeDraft(String(next));
    if (next !== settings.codeFontSize) {
      void updateSettings({ codeFontSize: next });
    }
  }, [codeSizeDraft, settings.codeFontSize, updateSettings]);

  const commitContentSize = useCallback(() => {
    const parsed = parseClampedFontSize(contentSizeDraft, {
      min: MIN_CONTENT_FONT_SIZE,
      max: MAX_CONTENT_FONT_SIZE,
    });
    const next = parsed ?? settings.contentFontSize;
    setContentSizeDraft(String(next));
    if (next !== settings.contentFontSize) {
      void updateSettings({ contentFontSize: next });
    }
  }, [contentSizeDraft, settings.contentFontSize, updateSettings]);

  // Live-while-typing: the in-progress drafts drive the preview without
  // committing to the global theme. Empty/invalid fields fall back to the
  // theme value inside the preview.
  const previewOverrides = useMemo(
    () => ({
      contentFontSize: sizeDraftToOverride(contentSizeDraft),
      monoFontFamily: monoFontDraft,
      codeFontSize: sizeDraftToOverride(codeSizeDraft),
    }),
    [codeSizeDraft, contentSizeDraft, monoFontDraft],
  );

  return (
    <div className="flex flex-col">
      <SettingsSection title={t("settings.appearance.theme.title")}>
        <ItemGroup>
          <ThemeRow value={settings.theme} onChange={handleThemeChange} />
          <TerminalAppearanceRow
            value={settings.terminalAppearance}
            onChange={handleTerminalAppearanceChange}
          />
        </ItemGroup>
      </SettingsSection>

      <SettingsSection title={t("settings.appearance.fonts.title")}>
        <ItemGroup>
          <FontFamilyRow
            title={t("settings.appearance.fonts.interfaceFont")}
            hint={t("settings.appearance.fonts.interfaceFontHint")}
            accessibilityLabel={t("settings.appearance.fonts.interfaceFontAccessibility")}
            placeholder={uiFontPlaceholder}
            value={settings.uiFontFamily}
            draft={uiFontDraft}
            onChangeDraft={setUiFontDraft}
            onCommit={commitUiFontFamily}
          />
          <FontSizeRow
            title={t("settings.appearance.fonts.interfaceSize")}
            hint={t("settings.appearance.fonts.interfaceSizeHint")}
            accessibilityLabel={t("settings.appearance.fonts.interfaceSizeAccessibility")}
            draft={uiBaseSizeDraft}
            onChangeDraft={handleUiBaseSizeChange}
            onCommit={commitUiBaseSize}
          />
          <FontSizeRow
            title={t("settings.appearance.fonts.contentSize")}
            hint={t("settings.appearance.fonts.contentSizeHint")}
            accessibilityLabel={t("settings.appearance.fonts.contentSizeAccessibility")}
            draft={contentSizeDraft}
            onChangeDraft={handleContentSizeChange}
            onCommit={commitContentSize}
          />
          <FontFamilyRow
            title={t("settings.appearance.fonts.codeFont")}
            hint={t("settings.appearance.fonts.codeFontHint")}
            accessibilityLabel={t("settings.appearance.fonts.codeFontAccessibility")}
            placeholder={monoFontPlaceholder}
            value={settings.monoFontFamily}
            draft={monoFontDraft}
            onChangeDraft={setMonoFontDraft}
            onCommit={commitMonoFontFamily}
          />
          <FontSizeRow
            title={t("settings.appearance.fonts.codeSize")}
            hint={t("settings.appearance.fonts.codeSizeHint")}
            accessibilityLabel={t("settings.appearance.fonts.codeSizeAccessibility")}
            draft={codeSizeDraft}
            onChangeDraft={handleCodeSizeChange}
            onCommit={commitCodeSize}
          />
        </ItemGroup>
      </SettingsSection>
      <SettingsSection title={t("settings.appearance.layout.title")}>
        <SettingsCard>
          <ContentWidthRow />
        </SettingsCard>
      </SettingsSection>
      <SettingsSection title={t("settings.appearance.syntax.title")}>
        <ItemGroup>
          <SyntaxRow value={settings.syntaxTheme} onChange={handleSyntaxThemeChange} />
        </ItemGroup>
        <div className="mt-4">
          <AppearancePreview overrides={previewOverrides} />
        </div>
      </SettingsSection>
    </div>
  );
}
