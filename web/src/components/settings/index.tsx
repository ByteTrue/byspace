// Port of archive/expo-app:packages/app/src/components/settings/index.tsx: the settings card, row and the
// switch / select / input / action rows built on it. Same props; the view is DOM.
import { useCallback, useMemo, useState, type ReactNode } from "react";
import { ArrowLeft, ChevronDown, ChevronRight, Plus } from "lucide-react";
import { cn } from "cn";
import { useIsCompactFormFactor } from "@/constants/layout";
import { Button } from "@/ui/button";
import { Item, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import { Switch } from "@/ui/switch";
import { ICON_SIZE } from "@/styles/theme";

export { SettingsGroup } from "@/widgets/settings-group";
export { SettingsSection } from "@/components/settings/headings/settings-section";

export interface SettingsSelectOption<TValue extends string = string> {
  value: TValue;
  label: string;
}

export interface SettingsRowProps {
  label: string;
  labelAccessory?: ReactNode;
  hint?: ReactNode;
  error?: string | null;
  leading?: ReactNode;
  right?: ReactNode;
  children?: ReactNode;
  onPress?: () => void;
  disabled?: boolean;
  muted?: boolean;
  link?: boolean;
  accessibilityLabel?: string;
  testID?: string;
  errorTestID?: string;
}

export interface SettingsSwitchProps extends SettingsRowProps {
  value: boolean;
  onValueChange(value: boolean): void;
  disabled?: boolean;
}

export interface SettingsActionProps extends SettingsRowProps {
  actionLabel: string;
  onPress(): void;
  disabled?: boolean;
}

export const SETTINGS_CARD_CLASS =
  "gap-0 overflow-hidden rounded-lg border border-border bg-card [&>*+*]:border-t! [&>*+*]:border-border!";

export function SettingsCard({
  children,
  className,
  testID,
}: {
  children: ReactNode;
  className?: string;
  testID?: string;
}) {
  return (
    <ItemGroup
      className={cn(
        SETTINGS_CARD_CLASS,
        "group-data-[settings-surface]/settings:gap-0! group-data-[settings-surface]/settings:bg-muted/40",
        className,
      )}
      data-testid={testID}
    >
      {children}
    </ItemGroup>
  );
}

export function SettingsRow({
  label,
  labelAccessory,
  hint,
  error,
  leading,
  right,
  children,
  onPress,
  disabled,
  muted,
  link,
  accessibilityLabel,
  testID,
  errorTestID,
}: SettingsRowProps) {
  const compact = useIsCompactFormFactor();
  const trailing = right ?? children;
  const content = (
    <>
      {leading ? (
        <div className="mr-3 flex shrink-0 items-center group-data-[settings-surface]/settings:mr-0">
          {leading}
        </div>
      ) : null}
      <div
        className={cn(
          "mr-3 flex min-w-0 shrink grow basis-40 flex-col group-data-[settings-surface]/settings:mr-0 group-data-[settings-surface]/settings:grow-[999]",
          hint
            ? "group-data-[settings-surface]/settings:basis-[120px]"
            : "group-data-[settings-surface]/settings:basis-[100px]",
          muted && "opacity-60",
        )}
      >
        <div className="flex min-w-0 flex-row items-center gap-2">
          <ItemTitle className="truncate font-normal text-foreground group-data-[settings-surface]/settings:line-clamp-none group-data-[settings-surface]/settings:whitespace-normal group-data-[settings-surface]/settings:leading-[17px]">
            {label}
          </ItemTitle>
          {labelAccessory}
        </div>
        {typeof hint === "string" ? (
          <ItemDescription className="mt-0.5 line-clamp-none text-xs leading-[17px] group-data-[settings-surface]/settings:mt-1 group-data-[settings-surface]/settings:leading-[15px] text-muted-foreground">
            {hint}
          </ItemDescription>
        ) : null}
        {hint !== undefined && hint !== null && typeof hint !== "string" ? (
          <div className="mt-0.5 text-xs leading-[17px] text-muted-foreground">{hint}</div>
        ) : null}
        {error ? (
          <ItemDescription
            role="alert"
            className="mt-0.5 line-clamp-none text-xs leading-[17px] group-data-[settings-surface]/settings:mt-1 group-data-[settings-surface]/settings:leading-[15px] text-destructive"
            data-testid={errorTestID}
          >
            {error}
          </ItemDescription>
        ) : null}
      </div>
      {trailing ? (
        <div className="flex min-w-0 max-w-full shrink items-center gap-2">{trailing}</div>
      ) : null}
      {link ? (
        <ChevronRight size={ICON_SIZE.sm} className="ml-1 shrink-0 text-muted-foreground" />
      ) : null}
    </>
  );

  if (onPress) {
    return (
      <Item
        asChild
        variant="default"
        className={cn(
          "w-full rounded-none border-0 text-left group-data-[settings-surface]/settings:min-h-[52px] group-data-[settings-surface]/settings:flex-wrap group-data-[settings-surface]/settings:gap-3 group-data-[settings-surface]/settings:py-4 group-data-[settings-surface]/settings:whitespace-normal",
          compact && "flex-wrap gap-3",
          disabled && "pointer-events-none opacity-50",
        )}
      >
        <Button
          variant="ghost"
          className="h-auto w-full justify-between rounded-none px-4 py-3 font-normal hover:bg-muted/50"
          onClick={onPress}
          disabled={disabled}
          aria-label={accessibilityLabel ?? label}
          data-testid={testID}
        >
          {content}
        </Button>
      </Item>
    );
  }

  return (
    <Item
      variant="default"
      className={cn(
        "w-full rounded-none border-0 px-4 py-3 group-data-[settings-surface]/settings:min-h-[52px] group-data-[settings-surface]/settings:gap-3 group-data-[settings-surface]/settings:py-4",
        compact && "flex-wrap gap-3",
      )}
      data-testid={testID}
    >
      {content}
    </Item>
  );
}

export function SettingsSwitch({ value, onValueChange, disabled, ...row }: SettingsSwitchProps) {
  return (
    <SettingsRow {...row} disabled={disabled}>
      <Switch
        checked={value}
        onCheckedChange={onValueChange}
        disabled={disabled}
        aria-label={row.label}
      />
    </SettingsRow>
  );
}

export function SettingsSelect<TValue extends string = string>({
  label,
  hint,
  error,
  value,
  options,
  placeholder,
  disabled,
  onValueChange,
  testID,
}: SettingsRowProps & {
  value: TValue;
  options: readonly SettingsSelectOption<TValue>[];
  placeholder?: string;
  onValueChange: (value: TValue) => void;
}) {
  return (
    <SettingsRow label={label} hint={hint} error={error} disabled={disabled} testID={testID}>
      <Select value={value} onValueChange={onValueChange} disabled={disabled}>
        <SelectTrigger aria-label={label}>
          <SelectValue placeholder={placeholder} />
        </SelectTrigger>
        <SelectContent align="end">
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </SettingsRow>
  );
}

export function SettingsAddRow({
  label,
  onPress,
  disabled,
  separated,
  testID,
}: {
  label: string;
  onPress: () => void;
  disabled?: boolean;
  separated?: boolean;
  testID?: string;
}) {
  return (
    <Item
      asChild
      variant="default"
      className={cn(
        "w-full rounded-none border-0 text-left group-data-[settings-surface]/settings:min-h-[52px] group-data-[settings-surface]/settings:flex-wrap group-data-[settings-surface]/settings:gap-3 group-data-[settings-surface]/settings:py-4 group-data-[settings-surface]/settings:whitespace-normal",
        separated && "border-t border-border",
      )}
    >
      <Button
        variant="ghost"
        className="h-auto w-full justify-start gap-3 rounded-none px-4 py-3 font-normal text-muted-foreground hover:bg-muted/50 hover:text-foreground"
        onClick={onPress}
        disabled={disabled}
        data-testid={testID}
      >
        <span className="flex size-5 shrink-0 items-center justify-center">
          <Plus size={ICON_SIZE.sm} />
        </span>
        <span>{label}</span>
      </Button>
    </Item>
  );
}

export function SettingsDetailRow({
  label,
  labelAccessory,
  value,
  hint,
  leading,
  right,
  onPress,
  disabled,
  accessibilityLabel,
  testID,
}: {
  label: string;
  labelAccessory?: ReactNode;
  value?: ReactNode;
  hint?: ReactNode;
  leading?: ReactNode;
  right?: ReactNode;
  onPress: () => void;
  disabled?: boolean;
  accessibilityLabel?: string;
  testID?: string;
}) {
  const rightNode = useMemo(
    () =>
      value !== undefined ? (
        <span className="truncate text-sm text-muted-foreground">{value}</span>
      ) : (
        right
      ),
    [right, value],
  );
  return (
    <SettingsRow
      label={label}
      labelAccessory={labelAccessory}
      hint={hint}
      leading={leading}
      right={rightNode}
      onPress={onPress}
      disabled={disabled}
      link
      accessibilityLabel={accessibilityLabel}
      testID={testID}
    />
  );
}

export function SettingsBackLink({
  label,
  onPress,
  testID,
}: {
  label: string;
  onPress: () => void;
  testID?: string;
}) {
  return (
    <div className="mb-3 flex flex-row items-center">
      <Button
        variant="ghost"
        size="sm"
        className="-ml-2 gap-1.5 text-muted-foreground hover:text-foreground"
        onClick={onPress}
        data-testid={testID}
      >
        <ArrowLeft size={ICON_SIZE.sm} />
        <span>{label}</span>
      </Button>
    </div>
  );
}

export function SettingsDetailHeader({
  title,
  subtitle,
  leading,
  right,
  backLabel,
  onBack,
  backTestID,
  testID,
  titleTestID,
}: {
  title: string;
  subtitle?: ReactNode;
  leading?: ReactNode;
  right?: ReactNode;
  backLabel?: string;
  onBack?: () => void;
  backTestID?: string;
  testID?: string;
  titleTestID?: string;
}) {
  const isCompact = useIsCompactFormFactor();
  return (
    <div className="mb-6 flex flex-col" data-testid={testID}>
      {!isCompact && onBack && backLabel ? (
        <SettingsBackLink label={backLabel} onPress={onBack} testID={backTestID} />
      ) : null}
      <div className="flex flex-row items-center justify-between gap-3">
        <div className="flex min-w-0 flex-row items-center gap-3">
          {leading}
          <div className="flex min-w-0 flex-col">
            <span
              className="truncate text-base font-medium text-foreground"
              data-testid={titleTestID ?? "settings-detail-header-title"}
            >
              {title}
            </span>
            {subtitle ? (
              <span className="truncate text-xs text-muted-foreground">{subtitle}</span>
            ) : null}
          </div>
        </div>
        {right ? <div className="flex shrink-0 items-center gap-2">{right}</div> : null}
      </div>
    </div>
  );
}

export function SettingsCollapsibleRow({
  label,
  labelAccessory,
  hint,
  summary,
  leading,
  trailing,
  expanded: controlledExpanded,
  defaultExpanded = false,
  onToggle,
  children,
  testID,
}: {
  label: string;
  labelAccessory?: ReactNode;
  hint?: ReactNode;
  summary?: ReactNode;
  leading?: ReactNode;
  trailing?: ReactNode;
  expanded?: boolean;
  defaultExpanded?: boolean;
  onToggle?: () => void;
  children?: ReactNode;
  testID?: string;
}) {
  const [internalExpanded, setInternalExpanded] = useState(defaultExpanded);
  const expanded = controlledExpanded ?? internalExpanded;
  const handleToggle = useCallback(() => {
    if (onToggle) {
      onToggle();
      return;
    }
    setInternalExpanded((current) => !current);
  }, [onToggle]);
  return (
    <div className="flex flex-col">
      <Item
        asChild
        variant="default"
        className="w-full rounded-none border-0 text-left group-data-[settings-surface]/settings:min-h-[52px] group-data-[settings-surface]/settings:flex-wrap group-data-[settings-surface]/settings:gap-3 group-data-[settings-surface]/settings:py-4 group-data-[settings-surface]/settings:whitespace-normal"
      >
        <Button
          variant="ghost"
          className="h-auto w-full justify-between rounded-none px-4 py-3 font-normal hover:bg-muted/50"
          onClick={handleToggle}
          aria-expanded={expanded}
          data-testid={testID}
        >
          <div className="flex min-w-0 flex-row items-center gap-3">
            {leading}
            <div className="flex min-w-0 flex-col text-left">
              <div className="flex min-w-0 flex-row items-center gap-2">
                <span className="truncate text-sm font-normal text-foreground">{label}</span>
                {labelAccessory}
              </div>
              {hint ? <span className="truncate text-xs text-muted-foreground">{hint}</span> : null}
            </div>
          </div>
          <div className="flex shrink-0 flex-row items-center gap-2">
            {!expanded && summary ? (
              <span className="max-w-[200px] truncate text-xs text-muted-foreground">
                {summary}
              </span>
            ) : null}
            {trailing}
            <ChevronDown
              size={ICON_SIZE.sm}
              className={cn("text-muted-foreground transition-transform", expanded && "rotate-180")}
            />
          </div>
        </Button>
      </Item>
      {expanded && children ? <div className="flex flex-col">{children}</div> : null}
    </div>
  );
}
