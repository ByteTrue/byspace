// Port of archive/expo-app:packages/app/src/screens/settings/appearance/sidebar-nav-section.tsx: sidebar entries — shortcut, reorder and visibility. Same logic, DOM view.
// Converted from the Expo file by archive/expo-app:web/scripts/port/sidebar-nav-section.py; edit it directly.
import { useCallback, useMemo, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { ArrowDown, ArrowUp, type LucideIcon } from "lucide-react";
import { Button } from "@/ui/button";
import { Shortcut } from "@/widgets/shortcut";
import { Switch } from "@/ui/switch";
import { Toggle } from "@/ui/toggle";
import { useShortcutKeys } from "@/hooks/use-shortcut-keys";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import {
  builtinSidebarNavLabelKey,
  builtinSidebarNavShortcutAction,
  isMenuSidebarNavId,
  type SidebarNavItem,
} from "@/sidebar-nav/model";
import { SIDEBAR_NAV_ICONS } from "@/sidebar-nav/use-sidebar-nav-entries";
import { useSidebarNavItems } from "@/sidebar-nav/use-sidebar-nav-items";
import { ICON_SIZE, type Theme } from "@/styles/theme";
import { withTheme } from "@/app/theme-object";
import { SettingsCard, SettingsRow } from "@/components/settings";
import { ButtonGroup } from "@/ui/button-group";

const mutedColorMapping = (theme: Theme) => ({ color: theme.colors.foregroundMuted });

const ThemedArrowUp = withTheme(ArrowUp);
const ThemedArrowDown = withTheme(ArrowDown);

const moveUpIcon = <ThemedArrowUp size={ICON_SIZE.xs} themeProps={mutedColorMapping} />;
const moveDownIcon = <ThemedArrowDown size={ICON_SIZE.xs} themeProps={mutedColorMapping} />;

function NavIcon({ Icon, color = "" }: { Icon: LucideIcon; color?: string }) {
  return <Icon size={ICON_SIZE.md} color={color} />;
}

const ThemedNavIcon = withTheme(NavIcon);

function navItemIcon(item: SidebarNavItem): LucideIcon {
  // Plugin sidebar groups are retired (issue 025 C6); only builtin items remain.
  return SIDEBAR_NAV_ICONS[item.id];
}

function navItemLabel(t: TFunction, item: SidebarNavItem): string {
  return t(builtinSidebarNavLabelKey(item.id));
}

/** Own component so the row can stay hook-free about which items have a shortcut. */
function NavItemShortcut({ item }: { item: SidebarNavItem }): ReactElement | null {
  const chord = useShortcutKeys(
    item.kind === "builtin" ? builtinSidebarNavShortcutAction(item.id) : null,
  );
  return chord ? <Shortcut chord={chord} /> : null;
}

interface SidebarNavRowProps {
  item: SidebarNavItem;
  isFirst: boolean;
  isLast: boolean;
  onMove: (key: string, direction: "up" | "down") => void;
  onSetCompact: (key: string, compact: boolean) => void;
  onSetVisible: (key: string, visible: boolean) => void;
}

function SidebarNavRow({
  item,
  isFirst,
  isLast,
  onMove,
  onSetCompact,
  onSetVisible,
}: SidebarNavRowProps): ReactElement {
  const { t } = useTranslation();
  const label = navItemLabel(t, item);
  // The items the Workspaces header owns have a place and presentation the layout decides, not
  // the user, so reorder and compact controls on their rows would do nothing. Visibility still
  // applies — switching them off removes them from their slot.
  const reorderable = isMenuSidebarNavId(item.id);

  const handleMoveUp = useCallback(() => onMove(item.key, "up"), [item.key, onMove]);
  const handleMoveDown = useCallback(() => onMove(item.key, "down"), [item.key, onMove]);
  const handleCompactChange = useCallback(
    (pressed: boolean) => onSetCompact(item.key, pressed),
    [item.key, onSetCompact],
  );
  const handleVisibleChange = useCallback(
    (visible: boolean) => onSetVisible(item.key, visible),
    [item.key, onSetVisible],
  );

  const leading = useMemo(
    () => <ThemedNavIcon Icon={navItemIcon(item)} themeProps={mutedColorMapping} />,
    [item],
  );
  const shortcut = useMemo(() => <NavItemShortcut item={item} />, [item]);
  return (
    <SettingsRow
      testID={`sidebar-nav-item-${item.key}`}
      label={label}
      leading={leading}
      labelAccessory={shortcut}
    >
      <div className="flex flex-row items-center gap-3">
        {reorderable ? (
          <>
            <Toggle
              variant="outline"
              size="sm"
              className="h-6 px-2 text-xs"
              pressed={item.compact}
              onPressedChange={handleCompactChange}
              data-testid={`sidebar-nav-compact-${item.key}`}
            >
              {t(
                item.compact
                  ? "settings.appearance.sidebar.compact"
                  : "settings.appearance.sidebar.overflow",
              )}
            </Toggle>
            <ButtonGroup>
              <Button
                variant="ghost"
                size="icon-xs"
                onClick={handleMoveUp}
                aria-label={t("settings.appearance.sidebar.moveUp")}
                data-testid={`sidebar-nav-move-up-${item.key}`}
                disabled={isFirst}
              >
                {moveUpIcon}
              </Button>
              <Button
                variant="ghost"
                size="icon-xs"
                onClick={handleMoveDown}
                aria-label={t("settings.appearance.sidebar.moveDown")}
                data-testid={`sidebar-nav-move-down-${item.key}`}
                disabled={isLast}
              >
                {moveDownIcon}
              </Button>
            </ButtonGroup>
          </>
        ) : null}
        <Switch
          checked={item.visible}
          onCheckedChange={handleVisibleChange}
          aria-label={label}
          data-testid={`sidebar-nav-toggle-${item.key}`}
        />
      </div>
    </SettingsRow>
  );
}

export function SidebarNavSection(): ReactElement {
  const { t } = useTranslation();
  const { items, setVisible, setCompact, move } = useSidebarNavItems();
  // The ends of the *reorderable* run, not of the list: the header's two items sit in the same
  // list but hold no reorder control, and counting them would leave the first reorderable row's
  // Move up enabled at the top of a run it cannot move within.
  const reorderableKeys = useMemo(
    () => items.filter((item) => isMenuSidebarNavId(item.id)).map((item) => item.key),
    [items],
  );

  return (
    <SettingsSection
      title={t("settings.appearance.sidebar.title")}
      info={t("settings.appearance.sidebar.description")}
      testID="sidebar-nav-section"
    >
      <SettingsCard>
        {items.map((item) => (
          <SidebarNavRow
            key={item.key}
            item={item}
            isFirst={reorderableKeys.indexOf(item.key) === 0}
            isLast={reorderableKeys.indexOf(item.key) === reorderableKeys.length - 1}
            onMove={move}
            onSetCompact={setCompact}
            onSetVisible={setVisible}
          />
        ))}
      </SettingsCard>
    </SettingsSection>
  );
}
