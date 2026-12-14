import { useCallback, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { Ellipsis, Server, X } from "lucide-react";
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
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";
import { SidebarGroup, SidebarSeparator } from "@/ui/sidebar";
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
  const handleClick = useCallback(() => {
    onBeforeNavigate?.();
    entry.onSelect?.();
  }, [entry, onBeforeNavigate]);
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
}: {
  entries: SidebarNavEntry[];
  onBeforeNavigate?: () => void;
}) {
  const { t } = useTranslation();
  const moreButtonRef = useRef<HTMLButtonElement | null>(null);
  const [moreOpen, setMoreOpen] = useState(false);
  const [hostsPickerOpen, setHostsPickerOpen] = useState(false);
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
          className={
            hasActiveOverflow
              ? "ml-auto shrink-0 bg-sidebar-accent text-sidebar-accent-foreground"
              : "ml-auto shrink-0"
          }
          data-testid="sidebar-nav-more"
        >
          <Ellipsis />
        </SidebarIconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        side="bottom"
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
  const { primary, more } = useMemo(() => {
    const directEntries = entries
      .filter((entry) => entry.compact && entry.id !== "hosts")
      .slice(0, 3);
    const primaryIds = new Set(directEntries.map((entry) => entry.id));
    const overflowEntries = entries.filter(
      (entry) => !primaryIds.has(entry.id) && !(entry.id === "hosts" && entry.compact),
    );
    const history = header.find((entry) => entry.id === "history");
    if (history) overflowEntries.unshift(history);
    return { primary: directEntries, more: overflowEntries };
  }, [entries, header]);
  const create = header.find((entry) => entry.id === "new-workspace");
  return (
    <div
      className="shrink-0 border-t px-3 pt-2 pb-[calc(env(safe-area-inset-bottom)+0.5rem)]"
      data-testid="compact-sidebar-footer"
    >
      <div className="flex items-center gap-2" data-testid="sidebar-nav-rows">
        {primary.map((entry) => (
          <NavCompactIcon key={entry.id} entry={entry} onBeforeNavigate={onBeforeNavigate} />
        ))}
        {more.length > 0 ? (
          <SidebarNavMoreMenu entries={more} onBeforeNavigate={onBeforeNavigate} />
        ) : null}
        {create ? <CompactCreateButton entry={create} onBeforeNavigate={onBeforeNavigate} /> : null}
      </div>
    </div>
  );
}

/**
 * The top sidebar region: up to five compact icon buttons per row on the left, and a right-pinned
 * More (`⋯`) overflow menu on the first row for items configured with `compact: false`.
 */
export function SidebarNavRows({
  onBeforeNavigate,
  onImportSession,
}: {
  onBeforeNavigate?: () => void;
  onImportSession?: () => void;
}) {
  const entries = useSidebarNavMenuEntries({ onImportSession });
  const compactEntries = useMemo(() => entries.filter((entry) => entry.compact), [entries]);
  const moreEntries = useMemo(() => entries.filter((entry) => !entry.compact), [entries]);
  if (entries.length === 0) return null;
  return (
    <>
      <SidebarGroup className="gap-1 px-2 pt-1.5 pb-1.5" data-testid="sidebar-nav-rows">
        <div className="flex flex-row items-start gap-1" data-testid="sidebar-nav-compact-row">
          {compactEntries.length > 0 ? (
            <div className="grid grid-cols-5 gap-1">
              {compactEntries.map((entry) => (
                <NavCompactIcon key={entry.id} entry={entry} onBeforeNavigate={onBeforeNavigate} />
              ))}
            </div>
          ) : null}
          {moreEntries.length > 0 ? (
            <SidebarNavMoreMenu entries={moreEntries} onBeforeNavigate={onBeforeNavigate} />
          ) : null}
        </div>
      </SidebarGroup>
      <SidebarSeparator />
    </>
  );
}
