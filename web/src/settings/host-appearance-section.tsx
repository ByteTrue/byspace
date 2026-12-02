// Port of archive/expo-app:packages/app/src/screens/settings/host-appearance-section.tsx: host name, icon, colour and badge, with a preview row; DOM view.
import { useCallback, useMemo, useState } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { ChevronDown, Pencil } from "lucide-react";
import { AdaptiveRenameModal } from "@/components/rename-modal";
import { WorkspaceMetaRow } from "@/sidebar/meta-row";
import { useToast } from "@/contexts/toast-context";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import {
  HOST_BADGE_DISPLAYS,
  HOST_COLORS,
  HOST_ICONS,
  normalizeDetectedHostIcon,
  resolveHostBadgeDisplay,
  resolveHostIcon,
  type HostBadgeDisplay,
  type HostColor,
  type HostIcon,
} from "@/hosts/appearance";
import { HostIconGlyph } from "@/hosts/host-icon-glyph";
import { useHostMutations } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { identityColor } from "@/styles/identity-colors";
import { ICON_SIZE, type Theme } from "@/styles/theme";
import type { HostProfile } from "@/types/host-connection";
import { withTheme } from "@/app/theme-object";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { keepFocusElsewhere } from "@/platform/menu-focus";
import { Item, ItemContent, ItemGroup, ItemTitle } from "@/ui/item";
import { Button } from "@/ui/button";

const ThemedChevronDown = withTheme(ChevronDown);
const ThemedPencil = withTheme(Pencil);

const mutedColorMapping = (theme: Theme) => ({ color: theme.colors.foregroundMuted });

function HostRenameButton({ host }: { host: HostProfile }) {
  const { t } = useTranslation();
  const { renameHost } = useHostMutations();
  const [isEditing, setIsEditing] = useState(false);

  const handleSubmit = useCallback(
    async (value: string) => {
      const nextLabel = value.trim();
      if (nextLabel === host.label.trim()) return;
      await renameHost(host.serverId, nextLabel);
    },
    [host.label, host.serverId, renameHost],
  );

  const openEditor = useCallback(() => setIsEditing(true), []);
  const closeEditor = useCallback(() => setIsEditing(false), []);

  return (
    <>
      <Button
        variant="ghost"
        size="icon-sm"
        type="button"
        onClick={openEditor}
        aria-label={t("settings.host.daemon.rename.editLabel")}
        data-testid="host-page-label-edit-button"
      >
        <ThemedPencil size={ICON_SIZE.sm} themeProps={mutedColorMapping} />
      </Button>

      <AdaptiveRenameModal
        visible={isEditing}
        title={t("settings.host.daemon.rename.title")}
        initialValue={host.label}
        placeholder={t("settings.host.daemon.rename.placeholder")}
        submitLabel={t("settings.host.daemon.rename.submit")}
        onClose={closeEditor}
        onSubmit={handleSubmit}
        testID="host-page-rename-modal"
      />
    </>
  );
}

function colorLabel(t: TFunction, color: HostColor): string {
  return t(`settings.host.appearance.color.options.${color}`);
}

function iconLabel(t: TFunction, icon: HostIcon): string {
  return t(`settings.host.appearance.icon.options.${icon}`);
}

function autoIconLabel(t: TFunction, detectedIcon: HostIcon | null): string {
  if (detectedIcon) {
    return t("settings.host.appearance.icon.autoDetected", {
      icon: iconLabel(t, detectedIcon),
    });
  }
  return t("settings.host.appearance.icon.auto");
}

function badgeDisplayLabel(t: TFunction, display: HostBadgeDisplay): string {
  return t(`settings.host.appearance.badge.options.${display}`);
}

function IconMenuItem({
  icon,
  color,
  selected,
  onChange,
}: {
  icon: HostIcon;
  color: HostColor;
  selected: boolean;
  onChange: (icon: HostIcon | null) => void;
}) {
  const { t } = useTranslation();
  const handleSelect = useCallback(() => onChange(icon), [icon, onChange]);
  return (
    <DropdownMenuCheckboxItem checked={selected} onSelect={handleSelect}>
      <HostIconGlyph icon={icon} color={color} size={ICON_SIZE.sm} />
      {iconLabel(t, icon)}
    </DropdownMenuCheckboxItem>
  );
}

function IconRow({
  icon,
  detectedIcon,
  resolvedIcon,
  color,
  onChange,
}: {
  icon: HostIcon | null;
  detectedIcon: HostIcon | null;
  resolvedIcon: HostIcon;
  color: HostColor;
  onChange: (icon: HostIcon | null) => void;
}) {
  const { t } = useTranslation();
  const autoLabel = autoIconLabel(t, detectedIcon);
  const selectedLabel = icon ? iconLabel(t, icon) : autoLabel;
  const handleSelectAuto = useCallback(() => onChange(null), [onChange]);
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{t("settings.host.appearance.icon.label")}</ItemTitle>
      </ItemContent>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            data-testid="host-appearance-icon"
            aria-label={t("settings.host.appearance.icon.accessibilityLabel", {
              value: selectedLabel,
            })}
          >
            <HostIconGlyph icon={resolvedIcon} color={color} size={ICON_SIZE.sm} />
            <span className="text-sm leading-[normal] text-foreground">{selectedLabel}</span>
            <ThemedChevronDown size={ICON_SIZE.sm} themeProps={mutedColorMapping} />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side="bottom"
          align="end"
          className="w-[220px]"
          onCloseAutoFocus={keepFocusElsewhere}
        >
          <DropdownMenuCheckboxItem checked={icon === null} onSelect={handleSelectAuto}>
            <HostIconGlyph icon={detectedIcon ?? "server"} color={color} size={ICON_SIZE.sm} />
            {autoLabel}
          </DropdownMenuCheckboxItem>
          <DropdownMenuSeparator />
          {HOST_ICONS.map((option) => (
            <IconMenuItem
              key={option}
              icon={option}
              color={color}
              selected={option === icon}
              onChange={onChange}
            />
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </Item>
  );
}

function ColorSwatch({ color }: { color: HostColor }) {
  const swatchStyle = useMemo(
    () => (color === "none" ? undefined : { backgroundColor: identityColor(color) }),
    [color],
  );
  return <span className="size-4 shrink-0 rounded-full border" style={swatchStyle} />;
}

function ColorMenuItem({
  color,
  selected,
  onChange,
}: {
  color: HostColor;
  selected: boolean;
  onChange: (color: HostColor) => void;
}) {
  const { t } = useTranslation();
  const handleSelect = useCallback(() => onChange(color), [color, onChange]);
  const leading = useMemo(() => <ColorSwatch color={color} />, [color]);
  return (
    <DropdownMenuCheckboxItem checked={selected} onSelect={handleSelect}>
      {leading}
      {colorLabel(t, color)}
    </DropdownMenuCheckboxItem>
  );
}

function ColorRow({ color, onChange }: { color: HostColor; onChange: (color: HostColor) => void }) {
  const { t } = useTranslation();
  const selectedLabel = colorLabel(t, color);
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{t("settings.host.appearance.color.label")}</ItemTitle>
      </ItemContent>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            aria-label={t("settings.host.appearance.color.accessibilityLabel", {
              value: selectedLabel,
            })}
          >
            <ColorSwatch color={color} />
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
          {HOST_COLORS.map((option) => (
            <ColorMenuItem
              key={option}
              color={option}
              selected={option === color}
              onChange={onChange}
            />
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </Item>
  );
}

function BadgeDisplayRow({
  badgeDisplay,
  onChange,
}: {
  badgeDisplay: HostBadgeDisplay;
  onChange: (badgeDisplay: HostBadgeDisplay) => void;
}) {
  const { t } = useTranslation();
  const selectedLabel = badgeDisplayLabel(t, badgeDisplay);
  return (
    <Item variant="outline">
      <ItemContent>
        <ItemTitle>{t("settings.host.appearance.badge.label")}</ItemTitle>
      </ItemContent>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            data-testid="host-appearance-badge-display"
            aria-label={t("settings.host.appearance.badge.accessibilityLabel", {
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
          {HOST_BADGE_DISPLAYS.map((option) => (
            <BadgeDisplayMenuItem
              key={option}
              display={option}
              selected={option === badgeDisplay}
              onChange={onChange}
            />
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </Item>
  );
}

function BadgeDisplayMenuItem({
  display,
  selected,
  onChange,
}: {
  display: HostBadgeDisplay;
  selected: boolean;
  onChange: (display: HostBadgeDisplay) => void;
}) {
  const { t } = useTranslation();
  const handleSelect = useCallback(() => onChange(display), [display, onChange]);
  return (
    <DropdownMenuCheckboxItem checked={selected} onSelect={handleSelect}>
      {badgeDisplayLabel(t, display)}
    </DropdownMenuCheckboxItem>
  );
}

/**
 * Shows explicit badge choices as the sidebar draws them. Automatic uses its visible, named form;
 * project cardinality still decides whether a real sidebar row shows it. The preview uses the real
 * component rather than a restyled copy.
 */
function BadgePreview({
  host,
  resolvedIcon,
  badgeDisplay,
}: {
  host: HostProfile;
  resolvedIcon: HostIcon;
  badgeDisplay: HostBadgeDisplay;
}) {
  const { t } = useTranslation();
  const hostBadge = useMemo(
    () =>
      badgeDisplay === "hidden"
        ? null
        : {
            serverId: host.serverId,
            label: host.label,
            color: host.appearance.color,
            icon: resolvedIcon,
            showLabel: badgeDisplay === "auto" || badgeDisplay === "name",
            display: badgeDisplay,
          },
    [badgeDisplay, host.serverId, host.label, host.appearance.color, resolvedIcon],
  );
  // Use the real sidebar row so badge styling stays aligned with the setting's visible form.
  return (
    <div
      className="flex flex-col items-start gap-1 border-t bg-sidebar px-4 py-3"
      data-testid="host-appearance-preview"
    >
      <span className="mb-0.5 text-xs leading-[normal] font-medium tracking-[0.5px] text-muted-foreground uppercase">
        PREVIEW
      </span>
      <span className="max-w-full shrink truncate text-sm leading-[normal] text-muted-foreground">
        {t("settings.host.appearance.preview.workspaceName")}
      </span>
      <WorkspaceMetaRow
        projectName={null}
        hostBadge={hostBadge}
        prHint={null}
        serviceSummary={null}
      />
    </div>
  );
}

export function HostAppearanceSection({ host }: { host: HostProfile }) {
  const { t } = useTranslation();
  const toast = useToast();
  const { setHostColor, setHostIcon, setHostBadgeDisplay } = useHostMutations();
  const detectedMachineKind = useSessionStore(
    (state) => state.sessions[host.serverId]?.serverInfo?.machineKind ?? null,
  );
  const detectedIcon = normalizeDetectedHostIcon(detectedMachineKind);
  const selectedIcon = normalizeDetectedHostIcon(host.appearance.icon);
  const resolvedIcon = resolveHostIcon({ appearance: host.appearance, detectedMachineKind });
  const badgeDisplay = resolveHostBadgeDisplay({ appearance: host.appearance });

  const handleColorChange = useCallback(
    async (color: HostColor) => {
      try {
        await setHostColor(host.serverId, color);
      } catch {
        toast.error(t("common.errors.unableToSave"));
      }
    },
    [host.serverId, setHostColor, t, toast],
  );
  const handleIconChange = useCallback(
    async (icon: HostIcon | null) => {
      try {
        await setHostIcon(host.serverId, icon);
      } catch {
        toast.error(t("common.errors.unableToSave"));
      }
    },
    [host.serverId, setHostIcon, t, toast],
  );
  const handleBadgeDisplayChange = useCallback(
    async (next: HostBadgeDisplay) => {
      try {
        await setHostBadgeDisplay(host.serverId, next);
      } catch {
        toast.error(t("common.errors.unableToSave"));
      }
    },
    [host.serverId, setHostBadgeDisplay, t, toast],
  );

  return (
    <SettingsSection title={t("settings.host.appearance.title")}>
      <ItemGroup>
        <Item variant="outline">
          <ItemContent>
            <ItemTitle>{t("settings.host.appearance.name.label")}</ItemTitle>
          </ItemContent>
          <div className="flex shrink flex-row items-center gap-2">
            <span className="shrink truncate text-sm leading-[normal] text-muted-foreground">
              {host.label}
            </span>
            <HostRenameButton host={host} />
          </div>
        </Item>
        <IconRow
          icon={selectedIcon}
          detectedIcon={detectedIcon}
          resolvedIcon={resolvedIcon}
          color={host.appearance.color}
          onChange={handleIconChange}
        />
        <ColorRow color={host.appearance.color} onChange={handleColorChange} />
        <BadgeDisplayRow badgeDisplay={badgeDisplay} onChange={handleBadgeDisplayChange} />
        <BadgePreview host={host} resolvedIcon={resolvedIcon} badgeDisplay={badgeDisplay} />
      </ItemGroup>
    </SettingsSection>
  );
}
