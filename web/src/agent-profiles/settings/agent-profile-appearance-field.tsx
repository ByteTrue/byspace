// Icon and colour in one shadcn Popover: a ToggleGroup of colours above, a ToggleGroup of icons
// redrawn in the chosen colour below. A colour keeps the popover open; an icon commits and closes.
import { useCallback, useMemo, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { ChevronDown } from "lucide-react";
import {
  AgentProfileGlyph,
  useAgentProfileColorValue,
} from "@/agent-profiles/internal/agent-profile-glyph";
import {
  AGENT_PROFILE_COLORS,
  AGENT_PROFILE_ICON_KEYS,
  resolveAgentProfileColor,
  resolveAgentProfileIconKey,
  type AgentProfileColor,
  type AgentProfileIconKey,
} from "@/agent-profiles/internal/profile-appearance";
import { ICON_SIZE } from "@/styles/theme";
import { Field, FieldLabel } from "@/ui/field";
import { Button } from "@/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { Separator } from "@/ui/separator";
import { ToggleGroup, ToggleGroupItem } from "@/ui/toggle-group";
import { cn } from "cn";

/** The icon group's value for "no icon" (ToggleGroup values are strings). */
const DEFAULT_ICON = "default";

/** Colours are named in host appearance; profiles reuse both the palette and its labels. */
function colorLabel(t: TFunction, color: AgentProfileColor): string {
  return t(`settings.host.appearance.color.options.${color}`);
}

function IconCell({
  iconKey,
  color,
  provider,
  serverId,
}: {
  iconKey: AgentProfileIconKey | null;
  color: AgentProfileColor;
  provider?: string;
  serverId?: string | null;
}) {
  return (
    <ToggleGroupItem
      value={iconKey ?? DEFAULT_ICON}
      size="lg"
      aria-label={iconKey ?? "default"}
      data-testid={`agent-profile-icon-cell-${iconKey ?? "default"}`}
    >
      <AgentProfileGlyph
        {...(iconKey ? { icon: iconKey } : { provider, serverId })}
        color={color}
        size={ICON_SIZE.lg}
      />
    </ToggleGroupItem>
  );
}

function ColorCell({ color }: { color: AgentProfileColor }) {
  const { t } = useTranslation();
  const swatchColor = useAgentProfileColorValue(color);
  const swatchStyle = useMemo(
    () => (color === "none" ? undefined : { backgroundColor: swatchColor }),
    [color, swatchColor],
  );
  return (
    <ToggleGroupItem
      value={color}
      size="sm"
      aria-label={colorLabel(t, color)}
      data-testid={`agent-profile-color-cell-${color}`}
    >
      <span className="size-4 rounded-full border bg-muted" style={swatchStyle} />
    </ToggleGroupItem>
  );
}

export function AgentProfileIconButton({
  label,
  icon,
  color,
  provider,
  serverId,
  onChange,
  size = "md",
  variant = "field",
  disabled = false,
  triggerTestID,
}: {
  label: string;
  icon: string;
  color: string;
  provider?: string;
  serverId?: string | null;
  onChange: (next: { icon: string; color: string }) => void;
  size?: "sm" | "md";
  variant?: "field" | "hero";
  disabled?: boolean;
  triggerTestID?: string;
}): ReactElement {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const selectedIcon = resolveAgentProfileIconKey(icon);
  const selectedColor = resolveAgentProfileColor(color);
  const handleColorChange = useCallback(
    (next: string) => {
      if (next) onChange({ icon, color: next === "none" ? "" : next });
    },
    [icon, onChange],
  );
  const handleIconChange = useCallback(
    (next: string) => {
      if (next) onChange({ icon: next === DEFAULT_ICON ? "" : next, color });
      setOpen(false);
    },
    [color, onChange],
  );
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          variant="outline"
          size={size === "sm" ? "sm" : "default"}
          className={cn(
            "shrink-0",
            variant === "hero" ? "relative size-10 rounded-lg p-0" : "px-2.5",
          )}
          disabled={disabled}
          aria-label={`${label} (${colorLabel(t, selectedColor)})`}
          data-testid={triggerTestID}
        >
          <AgentProfileGlyph
            {...(selectedIcon ? { icon: selectedIcon } : { provider, serverId })}
            color={selectedColor}
            size={variant === "hero" ? ICON_SIZE.lg : ICON_SIZE.md}
          />
          {variant === "hero" ? (
            <span className="absolute -right-1 -bottom-1 flex size-4 items-center justify-center rounded-full border border-border-accent bg-surface-1 text-muted-foreground">
              <ChevronDown className="size-3" />
            </span>
          ) : (
            <ChevronDown data-icon="inline-end" className="text-muted-foreground" />
          )}
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="w-auto"
        data-testid="agent-profile-appearance-picker"
      >
        <ToggleGroup
          type="single"
          value={selectedColor}
          onValueChange={handleColorChange}
          spacing={1}
          className="max-w-56 flex-wrap"
        >
          {AGENT_PROFILE_COLORS.map((option) => (
            <ColorCell key={option} color={option} />
          ))}
        </ToggleGroup>
        <Separator />
        <ToggleGroup
          type="single"
          value={selectedIcon ?? DEFAULT_ICON}
          onValueChange={handleIconChange}
          spacing={1}
          className="grid grid-cols-5"
        >
          <IconCell iconKey={null} color={selectedColor} provider={provider} serverId={serverId} />
          {AGENT_PROFILE_ICON_KEYS.map((key) => (
            <IconCell key={key} iconKey={key} color={selectedColor} />
          ))}
        </ToggleGroup>
      </PopoverContent>
    </Popover>
  );
}

export function AgentProfileAppearanceField({
  label,
  icon,
  color,
  provider,
  serverId,
  onChange,
  disabled = false,
  testID,
  triggerTestID,
}: {
  label: string;
  icon: string;
  color: string;
  provider?: string;
  serverId?: string | null;
  onChange: (next: { icon: string; color: string }) => void;
  disabled?: boolean;
  testID?: string;
  triggerTestID?: string;
}): ReactElement {
  return (
    <Field data-testid={testID}>
      <FieldLabel>{label}</FieldLabel>
      <AgentProfileIconButton
        label={label}
        icon={icon}
        color={color}
        provider={provider}
        serverId={serverId}
        onChange={onChange}
        disabled={disabled}
        triggerTestID={triggerTestID}
      />
    </Field>
  );
}
