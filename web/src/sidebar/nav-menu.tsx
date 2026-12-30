import { useSettings } from "@/hooks/use-settings";
import { useCallback, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { cn } from "cn";
import { setCommandCenterFocusRestoreElement } from "@/command-center/command-center-focus-restore";
import { useKeyboardShortcutsStore } from "@/keyboard/shortcuts-store";
import { Archive, Ellipsis, Server, X } from "lucide-react";
import { Button } from "@/ui/button";
import { SidebarDisplayPreferencesMenu } from "@/sidebar/display-preferences-menu";
import { useTranslation } from "react-i18next";
import { HostPicker } from "@/hosts/host-picker";
import { openHostOverview } from "@/navigation/settings-navigation";
import { router } from "@/platform/navigation";
import { useHosts } from "@/runtime/host-runtime";
import {
  SIDEBAR_NAV_TEST_IDS,
  useSidebarNavMenuEntries,
  useSidebarHeaderNavEntries,
  type SidebarNavEntry,
} from "@/sidebar-nav/use-sidebar-nav-entries";
import { SidebarHelpMenu, SidebarHelpSubmenu } from "@/sidebar/help-menu";
import { RecentProjectsMenu } from "@/sidebar/recent-projects-menu";
import { SidebarIconButton } from "@/sidebar/sidebar-icon-button";
import { useCompactCloseRequest } from "@/app/use-compact-close-request";
import { SidebarHeaderToggle } from "@/app/sidebar-toggle";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { buildSettingsAddHostRoute } from "@/utils/host-routes";
import { Shortcut } from "@/widgets/shortcut";

function sidebarHostOptionTestID(serverId: string): string {
  return `sidebar-host-row-${serverId}`;
}

function SidebarHostPicker({
  open,
  onOpenChange,
  anchorRef,
  onBeforeNavigate,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  anchorRef: RefObject<HTMLElement | null>;
  onBeforeNavigate?: () => void;
  children: ReactNode;
}) {
  const hosts = useHosts();
  const addHost = useCallback(() => {
    onBeforeNavigate?.();
    router.push(buildSettingsAddHostRoute(Date.now()));
  }, [onBeforeNavigate]);
  const openHostSettings = useCallback(
    (serverId: string) => {
      onBeforeNavigate?.();
      openHostOverview(serverId);
    },
    [onBeforeNavigate],
  );
  return (
    <HostPicker
      hosts={hosts}
      value=""
      onSelect={openHostSettings}
      open={open}
      onOpenChange={onOpenChange}
      anchorRef={anchorRef}
      includeAddHost
      onAddHost={addHost}
      showActiveConnection
      onOpenHostSettings={openHostSettings}
      searchable
      desktopPlacement="bottom-start"
      desktopMinWidth={240}
      addHostTestID="sidebar-host-add"
      hostOptionTestID={sidebarHostOptionTestID}
    >
      {children}
    </HostPicker>
  );
}

export function SidebarHostsIconButton({
  label,
  onBeforeNavigate,
}: {
  label: string;
  onBeforeNavigate?: () => void;
}) {
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const [isOpen, setIsOpen] = useState(false);
  const handleOpen = useCallback(() => setIsOpen(true), []);
  return (
    <SidebarHostPicker
      open={isOpen}
      onOpenChange={setIsOpen}
      anchorRef={triggerRef}
      onBeforeNavigate={onBeforeNavigate}
    >
      <SidebarIconButton
        ref={triggerRef}
        label={label}
        tooltipSide="bottom"
        onClick={handleOpen}
        data-testid="sidebar-hosts-trigger"
      >
        <Server />
      </SidebarIconButton>
    </SidebarHostPicker>
  );
}

function NavCompactIcon({
  entry,
  onBeforeNavigate,
}: {
  entry: SidebarNavEntry;
  onBeforeNavigate?: () => void;
}) {
  const handleClick = useCallback(
    (event: React.MouseEvent<HTMLButtonElement>) => {
      if (entry.id === "search" && !onBeforeNavigate)
        setCommandCenterFocusRestoreElement(event.currentTarget);
      onBeforeNavigate?.();
      entry.onSelect?.();
    },
    [entry, onBeforeNavigate],
  );
  if (entry.id === "hosts") {
    return <SidebarHostsIconButton label={entry.label} onBeforeNavigate={onBeforeNavigate} />;
  }
  if (entry.id === "help") {
    return <SidebarHelpMenu />;
  }
  const Icon = entry.icon;
  return (
    <SidebarIconButton
      label={entry.label}
      shortcutKeys={entry.shortcutKeys}
      tooltipSide="bottom"
      onClick={handleClick}
      aria-current={entry.isActive ? "page" : undefined}
      data-active={entry.isActive ? "true" : undefined}
      className={entry.isActive ? "bg-sidebar-accent text-sidebar-accent-foreground" : undefined}
      data-testid={SIDEBAR_NAV_TEST_IDS[entry.id]}
    >
      <Icon />
    </SidebarIconButton>
  );
}

function MoreMenuRow({
  entry,
  onBeforeNavigate,
  onOpenHostsPicker,
}: {
  entry: SidebarNavEntry;
  onBeforeNavigate?: () => void;
  onOpenHostsPicker: () => void;
}) {
  const handleSelect = useCallback(() => {
    if (entry.id === "hosts") {
      onOpenHostsPicker();
      return;
    }
    onBeforeNavigate?.();
    entry.onSelect?.();
  }, [entry, onBeforeNavigate, onOpenHostsPicker]);

  if (entry.id === "help") {
    return <SidebarHelpSubmenu label={entry.label} />;
  }

  const Icon = entry.icon;
  return (
    <DropdownMenuItem
      onSelect={handleSelect}
      aria-current={entry.isActive ? "page" : undefined}
      data-testid={SIDEBAR_NAV_TEST_IDS[entry.id]}
    >
      <Icon />
      <span>{entry.label}</span>
      {entry.shortcutKeys ? (
        <span className="ml-auto max-md:hidden">
          <Shortcut chord={entry.shortcutKeys} />
        </span>
      ) : null}
    </DropdownMenuItem>
  );
}

function SidebarNavMoreMenu({
  entries,
  onBeforeNavigate,
  desktop = false,
}: {
  entries: SidebarNavEntry[];
  onBeforeNavigate?: () => void;
  desktop?: boolean;
}) {
  const { t } = useTranslation();
  const moreButtonRef = useRef<HTMLButtonElement | null>(null);
  const [moreOpen, setMoreOpen] = useState(false);
  const [hostsPickerOpen, setHostsPickerOpen] = useState(false);
  useCompactCloseRequest(!desktop && moreOpen, () => setMoreOpen(false));
  const hasHostsInMore = entries.some((entry) => entry.id === "hosts");
  const hasActiveOverflow = entries.some((entry) => entry.isActive);

  const openHostsFromMore = useCallback(() => {
    setMoreOpen(false);
    setHostsPickerOpen(true);
  }, []);

  const dropdown = (
    <DropdownMenu open={moreOpen} onOpenChange={setMoreOpen}>
      <DropdownMenuTrigger asChild>
        <SidebarIconButton
          ref={moreButtonRef}
          label={t("sidebar.actions.more")}
          tooltipSide="bottom"
          data-active={hasActiveOverflow || moreOpen ? "true" : undefined}
          className={cn(
            "shrink-0",

            hasActiveOverflow && "bg-sidebar-accent text-sidebar-accent-foreground",
          )}
          data-testid="sidebar-nav-more"
        >
          <Ellipsis />
        </SidebarIconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        side="top"
        align="end"
        sideOffset={8}
        className="w-56"
        data-testid="sidebar-nav-more-menu"
      >
        {entries.map((entry) => (
          <MoreMenuRow
            key={entry.id}
            entry={entry}
            onBeforeNavigate={onBeforeNavigate}
            onOpenHostsPicker={openHostsFromMore}
          />
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );

  if (!hasHostsInMore) {
    return dropdown;
  }

  return (
    <SidebarHostPicker
      open={hostsPickerOpen}
      onOpenChange={setHostsPickerOpen}
      anchorRef={moreButtonRef}
      onBeforeNavigate={onBeforeNavigate}
    >
      {dropdown}
    </SidebarHostPicker>
  );
}

function CompactCreateButton({
  entry,
  onBeforeNavigate,
}: {
  entry: SidebarNavEntry;
  onBeforeNavigate: () => void;
}) {
  const select = useCallback(() => {
    onBeforeNavigate();
    entry.onSelect?.();
  }, [entry, onBeforeNavigate]);
  const Icon = entry.icon;
  return (
    <div className="ml-auto flex shrink-0 items-center gap-1">
      <RecentProjectsMenu onBeforeNavigate={onBeforeNavigate} />
      <Button
        size="icon-lg"
        className="size-12 rounded-full shadow-md [&_svg]:size-5"
        aria-label={entry.label}
        onClick={select}
        data-testid={SIDEBAR_NAV_TEST_IDS[entry.id]}
      >
        <Icon />
      </Button>
    </div>
  );
}

export function CompactSidebarHeader({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const entries = useSidebarNavMenuEntries();
  const hosts = entries.find((entry) => entry.id === "hosts" && entry.compact);
  return (
    <div
      className="flex shrink-0 items-center gap-2 border-b px-3 pt-[calc(env(safe-area-inset-top)+0.5rem)] pb-2"
      data-testid="compact-sidebar-header"
    >
      <span className="min-w-0 flex-1 text-sm font-medium">BySpace</span>
      <SidebarDisplayPreferencesMenu />
      {hosts ? <SidebarHostsIconButton label={hosts.label} onBeforeNavigate={onClose} /> : null}
      <Button
        variant="ghost"
        size="icon-lg"
        onClick={onClose}
        aria-label={t("sidebar.actions.closeSidebar")}
        data-testid="sidebar-close"
      >
        <X />
      </Button>
    </div>
  );
}

export function CompactSidebarFooter({
  onBeforeNavigate,
  onAddProject,
  onImportSession,
}: {
  onBeforeNavigate: () => void;
  onAddProject: () => void;
  onImportSession: () => void;
}) {
  const entries = useSidebarNavMenuEntries({ onAddProject, onImportSession });
  const header = useSidebarHeaderNavEntries();
  const preferences = useSettings((settings) => settings.sidebarNavItems);
  const { primary, more } = useMemo(() => {
    const directEntries = entries
      .filter(
        (entry) =>
          entry.compact &&
          entry.id !== "hosts" &&
          entry.id !== "add-project" &&
          ((entry.id !== "help" && entry.id !== "schedules") ||
            preferences.some((item) => item.key === entry.id && item.compact === true)),
      )
      .slice(0, 3);
    const primaryIds = new Set(directEntries.map((entry) => entry.id));
    const overflowEntries = entries.filter(
      (entry) => !primaryIds.has(entry.id) && !(entry.id === "hosts" && entry.compact),
    );
    const history = header.find((entry) => entry.id === "history");
    if (history) overflowEntries.unshift(history);
    return { primary: directEntries, more: overflowEntries };
  }, [entries, header, preferences]);
  const create = header.find((entry) => entry.id === "new-workspace");
  return (
    <div
      className="shrink-0 bg-gradient-to-t from-sidebar to-transparent px-3 pt-2 pb-[calc(env(safe-area-inset-bottom)+0.75rem)] pl-[max(0.75rem,env(safe-area-inset-left))] pr-[max(0.75rem,env(safe-area-inset-right))]"
      data-testid="compact-sidebar-footer"
    >
      <div className="flex items-center gap-2" data-testid="sidebar-nav-rows">
        <div className="flex items-center rounded-full border bg-popover p-0.5 text-popover-foreground shadow-md empty:hidden [&_button]:size-11 [&_button]:rounded-full [&_svg]:size-5">
          {primary.map((entry) => (
            <NavCompactIcon key={entry.id} entry={entry} onBeforeNavigate={onBeforeNavigate} />
          ))}
          {more.length > 0 ? (
            <SidebarNavMoreMenu entries={more} onBeforeNavigate={onBeforeNavigate} />
          ) : null}
        </div>
        {create ? <CompactCreateButton entry={create} onBeforeNavigate={onBeforeNavigate} /> : null}
      </div>
    </div>
  );
}

export function DesktopSidebarHeader() {
  const search = useSidebarNavMenuEntries().find((entry) => entry.id === "search" && entry.compact);
  const create = useSidebarHeaderNavEntries().find((entry) => entry.id === "new-workspace");
  return (
    <div
      className="flex h-9 shrink-0 items-center px-2 text-muted-foreground"
      data-testid="sidebar-brand-bar"
    >
      <SidebarHeaderToggle />
      <div className="ml-auto flex items-center">
        {search ? <NavCompactIcon entry={search} /> : null}
        {create ? <NavCompactIcon entry={create} /> : null}
      </div>
    </div>
  );
}

export function DesktopSidebarFooter({
  onAddProject,
  onImportSession,
}: {
  onAddProject: () => void;
  onImportSession: () => void;
}) {
  const entries = useSidebarNavMenuEntries({ onAddProject, onImportSession });
  const history = useSidebarHeaderNavEntries().find((entry) => entry.id === "history");
  const direct = entries.filter((entry) => entry.compact && entry.id !== "search");
  const { t } = useTranslation();
  const setOpen = useKeyboardShortcutsStore((state) => state.setCommandCenterOpen);
  const openArchive = useCallback(
    (event: React.MouseEvent<HTMLButtonElement>) => {
      setCommandCenterFocusRestoreElement(event.currentTarget);
      setOpen(true, "archived");
    },
    [setOpen],
  );
  const more = useMemo(() => {
    const items = entries.filter((entry) => !entry.compact);
    if (history) items.unshift(history);
    return items;
  }, [entries, history]);
  if (!history && !direct.length && !more.length) return null;
  // Keep the fixed archive action before Help and Settings in the default layout.
  const trailing = direct.findIndex((entry) => entry.id === "help" || entry.id === "settings");
  const split = trailing < 0 ? direct.length : trailing;
  const leading = direct.slice(0, split);
  const trailingEntries = direct.slice(split);
  const settings = trailingEntries.at(-1)?.id === "settings" ? trailingEntries.pop() : null;
  return (
    <div
      className="flex shrink-0 flex-wrap items-center px-2 py-1 text-muted-foreground [&_button]:size-7"
      data-testid="sidebar-nav-rows"
    >
      {leading.map((entry) => (
        <NavCompactIcon key={entry.id} entry={entry} />
      ))}
      {history ? (
        <SidebarIconButton
          label={t("sidebar.sections.archive")}
          tooltipSide="top"
          data-testid="sidebar-archived"
          onClick={openArchive}
        >
          <Archive />
        </SidebarIconButton>
      ) : null}
      <div className="ml-auto flex flex-wrap items-center">
        {trailingEntries.map((entry) => (
          <NavCompactIcon key={entry.id} entry={entry} />
        ))}
        {more.length ? <SidebarNavMoreMenu desktop entries={more} /> : null}
        {settings ? <NavCompactIcon entry={settings} /> : null}
      </div>
    </div>
  );
}
