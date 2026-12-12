import { useCallback, useMemo } from "react";
import { usePathname, router } from "@/platform/navigation";
import {
  ArrowRightLeft,
  CalendarClock,
  CircleHelp,
  FolderPlus,
  History,
  Import,
  Plus,
  Search,
  Server,
  Settings,
  type LucideIcon,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { useOpenAddProject } from "@/hooks/use-open-add-project";
import { useShortcutKeys } from "@/hooks/use-shortcut-keys";
import { useKeyboardShortcutsStore } from "@/keyboard/shortcuts-store";
import {
  builtinSidebarNavLabelKey,
  builtinSidebarNavShortcutAction,
  HEADER_SIDEBAR_NAV_IDS,
  isMenuSidebarNavId,
  type BuiltinSidebarNavId,
} from "@/sidebar-nav/model";
import { useSidebarNavItems } from "@/sidebar-nav/use-sidebar-nav-items";
import {
  buildNewWorkspaceRoute,
  buildSchedulesRoute,
  buildSessionsRoute,
  buildSettingsRoute,
  buildTunnelsRoute,
} from "@/utils/host-routes";
import type { ShortcutKey } from "@/utils/format-shortcut";

export interface SidebarNavEntry {
  id: BuiltinSidebarNavId;
  icon: LucideIcon;
  label: string;
  shortcutKeys: ShortcutKey[][] | null;
  isActive: boolean;
  compact: boolean;
  onSelect?: () => void;
}

export const SIDEBAR_NAV_ICONS: Record<BuiltinSidebarNavId, LucideIcon> = {
  "new-workspace": Plus,
  history: History,
  "add-project": FolderPlus,
  search: Search,
  schedules: CalendarClock,
  tunnels: ArrowRightLeft,
  hosts: Server,
  "import-session": Import,
  help: CircleHelp,
  settings: Settings,
};

/** testIDs for the nav entries. The top region and the header buttons render the same ids. */
export const SIDEBAR_NAV_TEST_IDS: Record<BuiltinSidebarNavId, string> = {
  "new-workspace": "sidebar-global-new-workspace",
  history: "sidebar-sessions",
  "add-project": "sidebar-add-project",
  search: "sidebar-search",
  schedules: "sidebar-schedules",
  tunnels: "sidebar-tunnels",
  hosts: "sidebar-hosts-trigger",
  "import-session": "sidebar-import-session",
  help: "sidebar-help",
  settings: "sidebar-settings",
};

export type MenuSidebarNavId = Exclude<BuiltinSidebarNavId, "new-workspace" | "history">;

/**
 * The entries the top sidebar region holds: the stored order, minus the Workspaces header buttons.
 */
export function useSidebarNavMenuEntries(options?: {
  onImportSession?: () => void;
  onAddProject?: () => void;
}): SidebarNavEntry[] {
  const onImportSessionProp = options?.onImportSession;
  const onAddProjectProp = options?.onAddProject;
  const { items } = useSidebarNavItems();
  const { t } = useTranslation();
  const pathname = usePathname();
  const openAddProject = useOpenAddProject();
  const setCommandCenterOpen = useKeyboardShortcutsStore((state) => state.setCommandCenterOpen);

  const addProjectShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("add-project"));
  const searchShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("search"));
  const schedulesShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("schedules"));
  const tunnelsShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("tunnels"));
  const hostsShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("hosts"));
  const importSessionShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("import-session"));
  const helpShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("help"));
  const settingsShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("settings"));

  const onAddProject = useCallback(() => {
    if (onAddProjectProp) {
      onAddProjectProp();
      return;
    }
    openAddProject();
  }, [onAddProjectProp, openAddProject]);

  const onSearch = useCallback(() => {
    setCommandCenterOpen(true);
  }, [setCommandCenterOpen]);

  const onSchedules = useCallback(() => {
    router.push(buildSchedulesRoute());
  }, []);

  const onTunnels = useCallback(() => {
    router.push(buildTunnelsRoute());
  }, []);

  const onImportSession = useCallback(() => {
    onImportSessionProp?.();
  }, [onImportSessionProp]);

  const onSettings = useCallback(() => {
    router.push(buildSettingsRoute());
  }, []);

  const entriesById = useMemo<Record<MenuSidebarNavId, Omit<SidebarNavEntry, "compact">>>(
    () => ({
      "add-project": {
        id: "add-project",
        icon: SIDEBAR_NAV_ICONS["add-project"],
        label: t(builtinSidebarNavLabelKey("add-project")),
        shortcutKeys: addProjectShortcut,
        isActive: false,
        onSelect: onAddProject,
      },
      search: {
        id: "search",
        icon: SIDEBAR_NAV_ICONS.search,
        label: t(builtinSidebarNavLabelKey("search")),
        shortcutKeys: searchShortcut,
        // Search opens the command center in place; it is not a route.
        isActive: false,
        onSelect: onSearch,
      },
      schedules: {
        id: "schedules",
        icon: SIDEBAR_NAV_ICONS.schedules,
        label: t(builtinSidebarNavLabelKey("schedules")),
        shortcutKeys: schedulesShortcut,
        isActive: pathname.includes("/schedules"),
        onSelect: onSchedules,
      },
      tunnels: {
        id: "tunnels",
        icon: SIDEBAR_NAV_ICONS.tunnels,
        label: t(builtinSidebarNavLabelKey("tunnels")),
        shortcutKeys: tunnelsShortcut,
        isActive: pathname.includes("/tunnels"),
        onSelect: onTunnels,
      },
      hosts: {
        id: "hosts",
        icon: SIDEBAR_NAV_ICONS.hosts,
        label: t(builtinSidebarNavLabelKey("hosts")),
        shortcutKeys: hostsShortcut,
        isActive: false,
      },
      "import-session": {
        id: "import-session",
        icon: SIDEBAR_NAV_ICONS["import-session"],
        label: t(builtinSidebarNavLabelKey("import-session")),
        shortcutKeys: importSessionShortcut,
        isActive: false,
        onSelect: onImportSession,
      },
      help: {
        id: "help",
        icon: SIDEBAR_NAV_ICONS.help,
        label: t(builtinSidebarNavLabelKey("help")),
        shortcutKeys: helpShortcut,
        isActive: false,
      },
      settings: {
        id: "settings",
        icon: SIDEBAR_NAV_ICONS.settings,
        label: t(builtinSidebarNavLabelKey("settings")),
        shortcutKeys: settingsShortcut,
        isActive: pathname.includes("/settings"),
        onSelect: onSettings,
      },
    }),
    [
      addProjectShortcut,
      helpShortcut,
      hostsShortcut,
      importSessionShortcut,
      onAddProject,
      onImportSession,
      onSchedules,
      onSearch,
      onSettings,
      onTunnels,
      pathname,
      schedulesShortcut,
      searchShortcut,
      settingsShortcut,
      t,
      tunnelsShortcut,
    ],
  );

  return useMemo(
    () =>
      items
        .filter(
          (item): item is typeof item & { id: MenuSidebarNavId } =>
            item.visible && isMenuSidebarNavId(item.id),
        )
        .map((item) => {
          const base = entriesById[item.id];
          return {
            id: base.id,
            icon: base.icon,
            label: base.label,
            shortcutKeys: base.shortcutKeys,
            isActive: base.isActive,
            compact: item.compact,
            onSelect: base.onSelect,
          };
        }),
    [items, entriesById],
  );
}

/**
 * The Workspaces header's two icon buttons, in a fixed order rather than the stored one.
 *
 * The header is a row of controls over one list, so the two entries appear where the layout puts
 * them; a user-set order between two icons nobody sees side by side would be an order nobody
 * could observe. Visibility still applies — see the Appearance section.
 */
export function useSidebarHeaderNavEntries(): SidebarNavEntry[] {
  const { items } = useSidebarNavItems();
  const { t } = useTranslation();
  const pathname = usePathname();
  const newWorkspaceShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("new-workspace"));
  const historyShortcut = useShortcutKeys(builtinSidebarNavShortcutAction("history"));

  // Route without a host: the screen resolver owns the initial host. A known route serverId
  // would bypass that chain, so this entry must not carry the active workspace's host.
  const onNewWorkspace = useCallback(() => {
    router.push(buildNewWorkspaceRoute());
  }, []);

  const onHistory = useCallback(() => {
    router.push(buildSessionsRoute());
  }, []);

  const entriesById = useMemo<Record<(typeof HEADER_SIDEBAR_NAV_IDS)[number], SidebarNavEntry>>(
    () => ({
      "new-workspace": {
        id: "new-workspace",
        icon: SIDEBAR_NAV_ICONS["new-workspace"],
        label: t(builtinSidebarNavLabelKey("new-workspace")),
        shortcutKeys: newWorkspaceShortcut,
        isActive: false,
        compact: true,
        onSelect: onNewWorkspace,
      },
      history: {
        id: "history",
        icon: SIDEBAR_NAV_ICONS.history,
        label: t(builtinSidebarNavLabelKey("history")),
        shortcutKeys: historyShortcut,
        isActive: pathname.includes("/sessions"),
        compact: true,
        onSelect: onHistory,
      },
    }),
    [historyShortcut, newWorkspaceShortcut, onHistory, onNewWorkspace, pathname, t],
  );

  return useMemo(() => {
    const visible = new Set(items.filter((item) => item.visible).map((item) => item.id));
    return HEADER_SIDEBAR_NAV_IDS.filter((id) => visible.has(id)).map((id) => entriesById[id]);
  }, [items, entriesById]);
}
