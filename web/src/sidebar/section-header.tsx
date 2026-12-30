import { useIsCompactFormFactor } from "@/constants/layout";
import { useSidebarModel } from "@/sidebar/sidebar-model";
import { useSidebarViewStore } from "@/sidebar/view-store";
import { SidebarDisplayPreferencesMenu } from "@/sidebar/display-preferences-menu";

export function WorkspacesSectionHeader() {
  const isCompact = useIsCompactFormFactor();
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
        {hasListControls ? <SidebarDisplayPreferencesMenu /> : null}
      </span>
    </div>
  );
}
