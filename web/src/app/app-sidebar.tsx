import { useCallback, useLayoutEffect, useRef, type RefObject } from "react";
import { GitBranch } from "lucide-react";
import { useSidebarModel } from "@/sidebar/sidebar-model";
import { useIsCompactFormFactor } from "@/constants/layout";
import { SidebarCalloutViewport } from "@/sidebar/sidebar-callout-context";
import { SidebarSelectionHost } from "@/sidebar-selection";
import { useOpenAddProject } from "@/hooks/use-open-add-project";
import { usePanelStore } from "@/stores/panel-store";
import { useSidebarViewStore } from "@/sidebar/view-store";
import { SidebarContent } from "@/ui/sidebar";
import { SidebarListSkeleton } from "@/sidebar/list-parts";
import { SidebarNavRows, CompactSidebarHeader, CompactSidebarFooter } from "@/sidebar/nav-menu";
import { SidebarWorkspaceList } from "@/sidebar/workspace-list";

const DEV_BUILD_LABEL = process.env.BYSPACE_DEV_BUILD_LABEL?.trim() || null;

/**
 * `onImportSession` opens the import sheet, which the chrome renders outside the sidebar: on a phone
 * the sidebar is a Sheet whose content unmounts when it closes, and the import sheet with it.
 */
export function AppSidebar({
  onImportSession,
  scrollTopRef,
}: {
  onImportSession: () => void;
  scrollTopRef: RefObject<number>;
}) {
  const listRef = useRef<HTMLDivElement>(null);
  const isCompact = useIsCompactFormFactor();
  const showMobileAgent = usePanelStore((state) => state.showMobileAgent);
  // On a phone the sidebar is a sheet over the page, so it gets out of the way of any navigation.
  const closeOnNavigate = isCompact ? showMobileAgent : undefined;
  const {
    allProjects,
    projects,
    hasProjectsBeforeFilter,
    resolvedProjectFilters,
    workspaceEntriesByKey,
    isInitialLoad,
    chiefWorkspaces,
    pinnedWorkspaces,
    activeStatusGroups,
    doneProjects,
    projectIconTargets,
    shortcutModel,
  } = useSidebarModel();
  useLayoutEffect(() => {
    if (!isInitialLoad && listRef.current) listRef.current.scrollTop = scrollTopRef.current;
  }, [isInitialLoad, scrollTopRef]);
  const rememberScroll = useCallback(() => {
    if (listRef.current) scrollTopRef.current = listRef.current.scrollTop;
  }, [scrollTopRef]);
  const hasActiveHostFilter = useSidebarViewStore((state) => state.hostFilters.length > 0);
  const openAddProject = useOpenAddProject();
  const addProject = useCallback(() => {
    closeOnNavigate?.();
    openAddProject();
  }, [closeOnNavigate, openAddProject]);
  // As the Expo app's sidebar: on a phone the drawer closes before the sheet opens.
  const importSession = useCallback(() => {
    closeOnNavigate?.();
    onImportSession();
  }, [closeOnNavigate, onImportSession]);

  return (
    <>
      {isCompact ? (
        <CompactSidebarHeader onClose={showMobileAgent} />
      ) : (
        <div className="shrink-0 empty:hidden">
          <SidebarNavRows onBeforeNavigate={closeOnNavigate} onImportSession={importSession} />
        </div>
      )}
      {/* overflow-x hidden as the Expo app's list: it scrolls up and down only. */}
      <SidebarContent
        ref={listRef}
        onScroll={rememberScroll}
        className="gap-0 overflow-x-hidden pb-4"
        data-testid="sidebar-workspace-list-scroll"
      >
        {isInitialLoad && !hasActiveHostFilter ? (
          <SidebarListSkeleton />
        ) : (
          <SidebarWorkspaceList
            chiefWorkspaces={chiefWorkspaces}
            pinnedWorkspaces={pinnedWorkspaces}
            activeStatusGroups={activeStatusGroups}
            doneProjects={doneProjects}
            projectIconTargets={projectIconTargets}
            allProjects={allProjects}
            projects={projects}
            hasProjectsBeforeFilter={hasProjectsBeforeFilter}
            hasActiveProjectFilter={resolvedProjectFilters.length > 0}
            workspaceEntriesByKey={workspaceEntriesByKey}
            shortcutIndexByWorkspaceKey={shortcutModel.shortcutIndexByWorkspaceKey}
            onWorkspacePress={closeOnNavigate}
            onAddProject={addProject}
            onImportSession={importSession}
          />
        )}
      </SidebarContent>
      {isCompact ? (
        <CompactSidebarFooter onBeforeNavigate={showMobileAgent} onImportSession={importSession} />
      ) : null}
      <SidebarSelectionHost workspaceEntriesByKey={workspaceEntriesByKey} />
      {/* As the Expo app's MobileSidebar, the phone panel has no callouts and no build label. */}
      {isCompact ? null : (
        <div className="shrink-0 empty:hidden">
          <SidebarCalloutViewport />
        </div>
      )}
      {DEV_BUILD_LABEL && !isCompact ? (
        <div
          className="flex shrink-0 items-center gap-1.5 border-t border-sidebar-border bg-sidebar-accent/50 px-3 py-1 text-xs text-muted-foreground"
          data-testid="dev-build-label"
          aria-label={`Development build: ${DEV_BUILD_LABEL}`}
        >
          <GitBranch className="size-3 shrink-0" />
          <span className="truncate">{DEV_BUILD_LABEL}</span>
        </div>
      ) : null}
    </>
  );
}
