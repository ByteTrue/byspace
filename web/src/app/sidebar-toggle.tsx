import { useCallback, useMemo } from "react";
import { Menu, PanelLeft } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router";
import { withTheme } from "@/app/theme-object";
import { HeaderToggleButton } from "@/components/headers/header-toggle-button";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useIsFocused } from "@/platform/route-focus";
import { selectIsAgentListOpen, usePanelStore } from "@/stores/panel-store";
import { Button } from "@/ui/button";
import { useSidebar } from "@/ui/sidebar";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { parseHostWorkspaceRouteFromPathname } from "@/utils/host-routes";
import { getShortcutOs } from "@/utils/shortcut-platform";
import { extraMutedIconColorMapping } from "@/widgets/icon-color";
import { Shortcut } from "@/widgets/shortcut";

const MAC_TOGGLE_KEYS = ["mod", "B"];
const OTHER_TOGGLE_KEYS = ["mod", "."];
// Matches ScreenHeader's 12px horizontal inset so the desktop toggle sits 4px from the edge
// whether hosted by the left sidebar brand bar (px-1) or by ScreenHeader (md:px-3).
const CONTENT_HEADER_TOGGLE_PULL_STYLE = { marginLeft: -8 };
const ThemedPanelLeft = withTheme(PanelLeft);

export type LeftSidebarToggleOwner = "mobile" | "sidebar" | "content" | "none";

/**
 * The desktop left-sidebar toggle stays pinned at the window's top-left corner across expand and
 * collapse by swapping between two hosts: the sidebar brand bar while expanded and the active
 * screen's header while collapsed.
 */
export function resolveLeftSidebarToggleOwner({
  isCompact,
  isSidebarExpanded,
  isFocusModeEnabled,
  isRouteOwningSidebar,
}: {
  isCompact: boolean;
  isSidebarExpanded: boolean;
  isFocusModeEnabled: boolean;
  isRouteOwningSidebar: boolean;
}): LeftSidebarToggleOwner {
  if (isCompact) return "mobile";
  if (isFocusModeEnabled || isRouteOwningSidebar) return "none";
  return isSidebarExpanded ? "sidebar" : "content";
}

function useLeftSidebarToggleState() {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  const isCompact = useIsCompactFormFactor();
  const { open: isSidebarExpanded } = useSidebar();
  const isFocusModeEnabled = usePanelStore((state) => state.desktop.focusModeEnabled);
  const isWorkspaceFocusModeEnabled =
    parseHostWorkspaceRouteFromPathname(pathname) !== null && isFocusModeEnabled;
  const isOpen = usePanelStore((state) => selectIsAgentListOpen(state, { isCompact }));
  const toggleAgentListForLayout = usePanelStore((state) => state.toggleAgentListForLayout);
  const toggle = useCallback(
    () => toggleAgentListForLayout({ isCompact }),
    [isCompact, toggleAgentListForLayout],
  );
  const owner = resolveLeftSidebarToggleOwner({
    isCompact,
    isSidebarExpanded,
    isFocusModeEnabled: isWorkspaceFocusModeEnabled,
    isRouteOwningSidebar: false,
  });

  return { t, isOpen, toggle, owner };
}

function DesktopSidebarToggleButton({
  isOpen,
  onToggle,
  pullLeft,
  t,
}: {
  isOpen: boolean;
  onToggle: () => void;
  pullLeft: boolean;
  t: (key: string) => string;
}) {
  const accessibilityState = useMemo(() => ({ expanded: isOpen }), [isOpen]);
  return (
    <HeaderToggleButton
      testID="menu-button"
      onPress={onToggle}
      tooltipLabel={t("shell.menu.toggleSidebar")}
      tooltipKeys={getShortcutOs() === "mac" ? MAC_TOGGLE_KEYS : OTHER_TOGGLE_KEYS}
      tooltipSide="bottom"
      style={pullLeft ? CONTENT_HEADER_TOGGLE_PULL_STYLE : undefined}
      accessible
      accessibilityRole="button"
      accessibilityLabel={isOpen ? t("shell.menu.close") : t("shell.menu.open")}
      accessibilityState={accessibilityState}
    >
      <ThemedPanelLeft size={16} strokeWidth={1.5} themeProps={extraMutedIconColorMapping} />
    </HeaderToggleButton>
  );
}

/** Host: the expanded desktop left sidebar's top brand bar. */
export function SidebarHeaderToggle() {
  const { t, isOpen, toggle, owner } = useLeftSidebarToggleState();
  if (owner !== "sidebar") return null;
  return <DesktopSidebarToggleButton isOpen={isOpen} onToggle={toggle} pullLeft={false} t={t} />;
}

/**
 * Host: the active screen's content header (used on compact layouts and when the desktop sidebar
 * is collapsed). Hidden when a workspace stays mounted behind a pushed screen (`WorkspaceLayer`).
 */
export function SidebarToggle() {
  const isFocused = useIsFocused();
  const { t, isOpen, toggle, owner } = useLeftSidebarToggleState();

  if (!isFocused) return null;
  if (owner === "content") {
    return <DesktopSidebarToggleButton isOpen={isOpen} onToggle={toggle} pullLeft t={t} />;
  }
  if (owner !== "mobile") return null;

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          data-testid="menu-button"
          aria-label={isOpen ? t("shell.menu.close") : t("shell.menu.open")}
          onClick={toggle}
        >
          <Menu />
        </Button>
      </TooltipTrigger>
      <TooltipContent side="bottom">
        {t("shell.menu.toggleSidebar")}
        <Shortcut keys={getShortcutOs() === "mac" ? MAC_TOGGLE_KEYS : OTHER_TOGGLE_KEYS} />
      </TooltipContent>
    </Tooltip>
  );
}
