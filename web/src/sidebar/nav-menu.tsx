import { useCallback, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { Ellipsis, Server } from "lucide-react";
import { useTranslation } from "react-i18next";
import { HostPicker } from "@/hosts/host-picker";
import { openHostOverview } from "@/navigation/settings-navigation";
import { router } from "@/platform/navigation";
import { useHosts } from "@/runtime/host-runtime";
import {
  SIDEBAR_NAV_TEST_IDS,
  useSidebarNavMenuEntries,
  type SidebarNavEntry,
} from "@/sidebar-nav/use-sidebar-nav-entries";
import { SidebarHelpMenu, SidebarHelpSubmenu } from "@/sidebar/help-menu";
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

function SidebarHostsIconButton({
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
