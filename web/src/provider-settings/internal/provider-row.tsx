import { Check } from "lucide-react";
import { useMemo, type ReactNode } from "react";
import { SettingsRow } from "@/components/settings";
import { Spinner } from "@/ui/spinner";
import { ICON_SIZE } from "@/styles/theme";
import { ProviderGlyph } from "./provider-glyph";

/**
 * One provider row in the Providers list or the Add-provider sheet: glyph, name, one-line
 * subtitle, and a right-hand affordance.
 */
export function ProviderRow({
  serverId,
  provider,
  label,
  hint,
  error,
  muted,
  link = true,
  right,
  onPress,
  disabled,
  accessibilityLabel,
  testID,
}: {
  serverId: string;
  provider: string;
  label: string;
  hint?: string;
  error?: string | null;
  muted?: boolean;
  link?: boolean;
  right?: ReactNode;
  onPress?: () => void;
  disabled?: boolean;
  accessibilityLabel?: string;
  testID?: string;
}) {
  const leading = useMemo(
    () => <ProviderGlyph serverId={serverId} provider={provider} />,
    [provider, serverId],
  );
  return (
    <SettingsRow
      leading={leading}
      label={label}
      hint={hint}
      error={error}
      muted={muted}
      link={link}
      right={right}
      onPress={onPress}
      disabled={disabled}
      accessibilityLabel={accessibilityLabel}
      testID={testID}
    />
  );
}

export function CatalogAddedTag({ label }: { label: string }) {
  return (
    <div className="flex flex-row items-center gap-1">
      <Check size={ICON_SIZE.sm} className="text-muted-foreground" />
      <span className="text-xs text-muted-foreground">{label}</span>
    </div>
  );
}

export function CatalogAddingIndicator() {
  return <Spinner className="size-4 text-muted-foreground" />;
}
