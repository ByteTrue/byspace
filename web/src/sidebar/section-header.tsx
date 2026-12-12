import { useIsCompactFormFactor } from "@/constants/layout";
import { useCallback } from "react";
import { useSidebarModel } from "@/sidebar/sidebar-model";
import {
  SIDEBAR_NAV_TEST_IDS,
  useSidebarHeaderNavEntries,
} from "@/sidebar-nav/use-sidebar-nav-entries";
import { useSidebarViewStore } from "@/sidebar/view-store";
import { SidebarDisplayPreferencesMenu } from "@/sidebar/display-preferences-menu";
import { SidebarIconButton } from "@/sidebar/sidebar-icon-button";

type HeaderEntry = ReturnType<typeof useSidebarHeaderNavEntries>[number];

function HeaderNavButton({
  entry,
  onBeforeNavigate,
}: {
  entry: HeaderEntry;
  onBeforeNavigate?: () => void;
}) {
  const handleClick = useCallback(() => {
    onBeforeNavigate?.();
    entry.onSelect?.();
  }, [entry, onBeforeNavigate]);
  const Icon = entry.icon;
  return (
    <SidebarIconButton
      label={entry.label}
      shortcutKeys={entry.shortcutKeys}
      onClick={handleClick}
      data-testid={SIDEBAR_NAV_TEST_IDS[entry.id]}
    >
      <Icon />
    </SidebarIconButton>
  );
}

/**
 * The "Workspaces" header with New workspace, History, and display preferences.
 */
export function WorkspacesSectionHeader({ onBeforeNavigate }: { onBeforeNavigate?: () => void }) {
  const isCompact = useIsCompactFormFactor();
  const headerEntries = useSidebarHeaderNavEntries();
  const { allProjects } = useSidebarModel();
  const hasActiveHostFilter = useSidebarViewStore((state) => state.hostFilters.length > 0);
  const hasListControls = allProjects.length > 0 || hasActiveHostFilter;
  if (isCompact) return null;
  return (
    <div className="flex shrink-0 items-center gap-2 pt-1.5 pr-3 pb-1 pl-4">
      <span className="min-w-0 flex-1 truncate text-xs font-medium text-muted-foreground">
        Workspaces
      </span>
      <span className="flex shrink-0 items-center gap-1">
        {headerEntries.map((entry) => (
          <HeaderNavButton key={entry.id} entry={entry} onBeforeNavigate={onBeforeNavigate} />
        ))}
        {hasListControls ? <SidebarDisplayPreferencesMenu /> : null}
      </span>
    </div>
  );
}
