import { useCallback, useMemo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  MCP_SERVER_PERMISSION_PRESET_ORDER,
  type McpServerPermissionPreset,
} from "@/protocol/messages";
import { useToast } from "@/contexts/toast-context";
import * as Clipboard from "@/platform/clipboard";
import { Button } from "@/ui/button";
import { Item, ItemContent, ItemDescription, ItemTitle } from "@/ui/item";

export const DEFAULT_PRESET: McpServerPermissionPreset = "read";

export function PresetPicker({
  value,
  onChange,
  testID,
}: {
  value: McpServerPermissionPreset;
  onChange(preset: McpServerPermissionPreset): void;
  testID?: string;
}) {
  const { t } = useTranslation();
  const selectRead = useCallback(() => onChange("read"), [onChange]);
  const selectOrchestrate = useCallback(() => onChange("orchestrate"), [onChange]);
  const selectFull = useCallback(() => onChange("full"), [onChange]);
  const handlers = useMemo<Record<McpServerPermissionPreset, () => void>>(
    () => ({ read: selectRead, orchestrate: selectOrchestrate, full: selectFull }),
    [selectFull, selectOrchestrate, selectRead],
  );
  return (
    <div className="flex flex-col gap-2">
      <span className="text-sm font-medium">{t("mcpServer.presets.label")}</span>
      <div className="flex flex-wrap gap-2" role="group">
        {MCP_SERVER_PERMISSION_PRESET_ORDER.map((preset) => (
          <Button
            key={preset}
            type="button"
            size="sm"
            variant={value === preset ? "default" : "outline"}
            aria-pressed={value === preset}
            onClick={handlers[preset]}
            data-testid={testID ? `${testID}-${preset}` : undefined}
          >
            {t(`mcpServer.presets.${preset}`)}
          </Button>
        ))}
      </div>
      <span className="text-xs text-muted-foreground">{t(`mcpServer.presets.${value}Hint`)}</span>
    </div>
  );
}

export function useCopy() {
  const { t } = useTranslation();
  const toast = useToast();
  return useCallback(
    (text: string) => {
      void (async () => {
        try {
          await Clipboard.writeText(text);
          toast.copied();
        } catch {
          toast.error(t("common.errors.error"));
        }
      })();
    },
    [t, toast],
  );
}

export function CopyBlock({
  label,
  value,
  large = false,
  testID,
}: {
  label: string;
  value: string;
  large?: boolean;
  testID?: string;
}) {
  const { t } = useTranslation();
  const copy = useCopy();
  const onCopy = useCallback(() => copy(value), [copy, value]);
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <span className="text-sm font-medium">{label}</span>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={onCopy}
          data-testid={testID ? `${testID}-copy` : undefined}
        >
          {t("common.actions.copy")}
        </Button>
      </div>
      <div className="rounded-md border border-border bg-muted/40 px-3 py-2">
        <span
          className={
            large
              ? "block select-all text-center font-mono text-xl tracking-wider"
              : "block select-all break-all font-mono text-sm"
          }
          data-testid={testID}
        >
          {value}
        </span>
      </div>
    </div>
  );
}

export function Steps({ text }: { text: string }) {
  const lines = useMemo(() => text.split("\n").filter((line) => line.trim().length > 0), [text]);
  return (
    <ol className="flex flex-col gap-2">
      {lines.map((step, index) => (
        <li key={step} className="flex gap-2 text-sm">
          <span className="min-w-4 text-muted-foreground">{index + 1}.</span>
          <span className="flex-1">{step}</span>
        </li>
      ))}
    </ol>
  );
}

export function ActionRow({
  label,
  hint,
  error,
  errorTestID,
  actionLabel,
  onPress,
  disabled = false,
  testID,
  leading,
}: {
  label: string;
  hint?: string;
  error?: string;
  errorTestID?: string;
  actionLabel: string;
  onPress: () => void;
  disabled?: boolean;
  testID?: string;
  leading?: ReactNode;
}) {
  const handleClick = useCallback(() => {
    if (!disabled) onPress();
  }, [disabled, onPress]);
  const handleKeyDown = useCallback(
    (event: React.KeyboardEvent<HTMLDivElement>) => {
      if (disabled) return;
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        onPress();
      }
    },
    [disabled, onPress],
  );
  return (
    <Item
      variant="outline"
      onClick={handleClick}
      onKeyDown={handleKeyDown}
      tabIndex={disabled ? -1 : 0}
      role="button"
      aria-disabled={disabled ? true : undefined}
      data-testid={testID}
      className={
        disabled
          ? "pointer-events-none cursor-default opacity-50"
          : "cursor-pointer hover:bg-muted/50"
      }
    >
      {leading ? <div className="mr-2 flex shrink-0 items-center">{leading}</div> : null}
      <ItemContent>
        <ItemTitle>{label}</ItemTitle>
        {hint ? <ItemDescription>{hint}</ItemDescription> : null}
        {error ? (
          <ItemDescription role="alert" className="text-destructive" data-testid={errorTestID}>
            {error}
          </ItemDescription>
        ) : null}
      </ItemContent>
      <span
        role="button"
        tabIndex={-1}
        className="ml-auto shrink-0 rounded-md border border-input px-2.5 py-1 text-xs font-medium"
      >
        {actionLabel}
      </span>
    </Item>
  );
}
