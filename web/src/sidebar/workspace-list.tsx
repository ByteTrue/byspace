import { useProjectPickerHost } from "@/navigation/use-project-picker-host";
import { useCallback, useMemo, useRef, useState, type ReactNode } from "react";
import { ChevronDown, CircleAlert, CircleCheck, CircleDot, CircleX } from "lucide-react";
import { useLocation } from "react-router";
import { useTranslation } from "react-i18next";
import { isHomeProjectViewKey } from "@/chief/home-workspace";
import { useSidebarRowItems } from "@/sidebar/display-preferences/model";
import type { HostBadgeModel } from "@/hosts/appearance";
import { useHostBadges } from "@/hosts/use-host-badges";
import { useLocalDaemonServerId } from "@/hooks/use-is-local-daemon";
import { useSettings } from "@/hooks/use-settings";
import { useShowShortcutBadges } from "@/sidebar/use-show-shortcut-badges";
import {
  useSidebarWorkspacePinController,
  type ToggleSidebarWorkspacePin,
} from "@/sidebar/use-sidebar-workspace-pin";
import {
  resolveProjectHostBadge,
  shouldShowProjectHostLabels,
  type SidebarProjectEntry,
  type SidebarWorkspaceEntry,
  type SidebarWorkspacePlacement,
} from "@/sidebar/use-sidebar-workspaces-list";
import { useProjectIcons } from "@/projects/icons";
import { useHostRuntimeConnectionStatuses, useHosts } from "@/runtime/host-runtime";
import { useActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { useSidebarOrderStore } from "@/sidebar/order-store";
import { hasActiveSidebarLabelFilter, useSidebarViewStore } from "@/sidebar/view-store";
import { router } from "@/platform/navigation";
import { buildNewWorkspaceRoute, parseHostWorkspaceRouteFromPathname } from "@/utils/host-routes";
import { buildProjectRowCues } from "@/sidebar/project-row-cue";
import { hasVisibleOrderChanged, mergeWithRemainder } from "@/sidebar/reorder";
import {
  buildPreferredServerIdsByProjectViewKey,
  isSamePreferredServerIds,
  type SidebarProjectIconTarget,
} from "@/sidebar/project-row-model";
import type { StatusBucket, StatusGroup as StatusGroupModel } from "@/sidebar/status-view-model";
import { SortableList, type SortableItemProps } from "@/widgets/sortable-list";
import { SidebarGroupLabel, SidebarMenu } from "@/ui/sidebar";
import { isWorkspaceSelected, ProjectBlock } from "@/sidebar/project-block";
import {
  PinnedSectionHeader,
  SidebarFilterEmptyState,
  SidebarProjectEmptyState,
  SidebarWorkspacesEmptyState,
} from "@/sidebar/list-parts";
import { WorkspacesSectionHeader } from "@/sidebar/section-header";
import { WorkspaceRow } from "@/sidebar/workspace-row";

/** Everything a row needs that is the same for every row in the list. */
interface ListContext {
  workspaceEntriesByKey: ReadonlyMap<string, SidebarWorkspaceEntry>;
  projectIconByProjectViewKey: ReadonlyMap<string, string | null>;
  shortcutIndexByWorkspaceKey: Map<string, number>;
  showShortcutBadges: boolean;
  hostBadgeByServerId: ReadonlyMap<string, HostBadgeModel>;
  autoHostLabelProjectKeys: ReadonlySet<string>;
  hostLabelByServerId: ReadonlyMap<string, string>;
  projectNameCueByViewKey: ReadonlyMap<string, string>;
  preferredServerIdsByProjectViewKey: ReadonlyMap<string, readonly string[]>;
  onToggleWorkspacePin: ToggleSidebarWorkspacePin;
  onWorkspacePress?: () => void;
  selectionEnabled: boolean;
}

/**
 * A workspace shown outside a Project block: Chief at top (no Project context),
 * Pinned below Chief, or Active grouped by status (both show Project context).
 */
function DetachedWorkspaceRow({
  workspace,
  context,
  showProjectContext = true,
  sortable,
}: {
  workspace: SidebarWorkspaceEntry;
  context: ListContext;
  showProjectContext?: boolean;
  sortable?: SortableItemProps;
}) {
  const selection = useActiveWorkspaceSelection();
  return (
    <WorkspaceRow
      workspace={workspace}
      hostBadge={resolveProjectHostBadge({
        badge: context.hostBadgeByServerId.get(workspace.serverId),
        showAutoLabel: context.autoHostLabelProjectKeys.has(workspace.projectViewKey),
      })}
      leadingProjectName={showProjectContext ? workspace.projectName : null}
      leadingProjectNameCue={
        showProjectContext
          ? (context.projectNameCueByViewKey.get(workspace.projectViewKey) ?? null)
          : null
      }
      leadingProjectIconDataUri={
        showProjectContext
          ? (context.projectIconByProjectViewKey.get(workspace.projectViewKey) ?? null)
          : null
      }
      selected={isWorkspaceSelected({
        selection,
        serverId: workspace.serverId,
        workspaceId: workspace.workspaceId,
        enabled: context.selectionEnabled,
      })}
      shortcutNumber={context.shortcutIndexByWorkspaceKey.get(workspace.workspaceKey) ?? null}
      showShortcutBadge={context.showShortcutBadges}
      canCopyBranchName={showProjectContext && workspace.projectKind === "git"}
      canPin={showProjectContext}
      onToggleWorkspacePin={context.onToggleWorkspacePin}
      onWorkspacePress={context.onWorkspacePress}
      sortable={sortable}
    />
  );
}

const workspaceKeyOf = (workspace: { workspaceKey: string }) => workspace.workspaceKey;
const projectKeyOf = (project: SidebarProjectEntry) => project.viewKey;

function ChiefSection({
  workspaces,
  context,
}: {
  workspaces: SidebarWorkspaceEntry[];
  context: ListContext;
}) {
  if (workspaces.length === 0) return null;
  return (
    <div className="flex flex-col pb-2" data-testid="sidebar-chief-section">
      <SidebarMenu data-testid="sidebar-chief-list">
        {workspaces.map((workspace) => (
          <DetachedWorkspaceRow
            key={workspace.workspaceKey}
            workspace={workspace}
            context={context}
            showProjectContext={false}
          />
        ))}
      </SidebarMenu>
    </div>
  );
}

function PinnedSection({
  workspaces,
  context,
  onReorder,
}: {
  workspaces: SidebarWorkspaceEntry[];
  context: ListContext;
  onReorder: (workspaces: SidebarWorkspaceEntry[]) => void;
}) {
  const renderRow = useCallback(
    (workspace: SidebarWorkspaceEntry, sortable: SortableItemProps) => (
      <DetachedWorkspaceRow
        key={workspace.workspaceKey}
        workspace={workspace}
        context={context}
        sortable={sortable}
      />
    ),
    [context],
  );
  if (workspaces.length === 0) return null;
  return (
    <div className="flex flex-col pb-2" data-testid="sidebar-pinned-section">
      <PinnedSectionHeader />
      <SidebarMenu data-testid="sidebar-pinned-list">
        <SortableList
          items={workspaces}
          getId={workspaceKeyOf}
          onReorder={onReorder}
          render={renderRow}
        />
      </SidebarMenu>
    </div>
  );
}

const STATUS_GROUP_ICON: Record<StatusBucket, ReactNode> = {
  needs_input: <CircleAlert className="size-3.5 text-status-dot-warning" />,
  failed: <CircleX className="size-3.5 text-status-dot-danger" />,
  attention: <CircleCheck className="size-3.5 text-status-dot-success" />,
  running: <CircleDot className="size-3.5 text-status-dot-running" />,
  done: <CircleCheck className="size-3.5 text-muted-foreground" />,
};

function StatusGroup({ group, context }: { group: StatusGroupModel; context: ListContext }) {
  const { t } = useTranslation();
  const [collapsed, setCollapsed] = useState(false);
  const toggle = useCallback(() => setCollapsed((value) => !value), []);
  return (
    <div className="flex flex-col pb-2">
      {group.label ? (
        <SidebarGroupLabel asChild data-testid={`sidebar-status-group-${group.bucket}`}>
          <button
            type="button"
            aria-expanded={!collapsed}
            onClick={toggle}
            className="group w-full hover:bg-sidebar-accent"
          >
            <span className="mr-2 flex size-4 items-center justify-center">
              {STATUS_GROUP_ICON[group.bucket]}
            </span>
            {t(`sidebar.groups.${group.bucket}`)}
            <ChevronDown className="ml-auto size-3 opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100 group-aria-[expanded=false]:-rotate-90 group-aria-[expanded=false]:opacity-100" />
          </button>
        </SidebarGroupLabel>
      ) : null}
      <SidebarMenu
        className={group.label && collapsed ? "hidden!" : undefined}
        data-testid={`sidebar-status-group-rows-${group.bucket}`}
      >
        {group.rows.map((workspace) => (
          <DetachedWorkspaceRow
            key={workspace.workspaceKey}
            workspace={workspace}
            context={context}
          />
        ))}
      </SidebarMenu>
    </div>
  );
}

function ProjectBlockItem({
  project,
  context,
  sortable,
}: {
  project: SidebarProjectEntry;
  context: ListContext;
  sortable?: SortableItemProps;
}) {
  const activeWorkspaceSelection = useActiveWorkspaceSelection();
  return (
    <ProjectBlock
      project={project}
      workspaceEntriesByKey={context.workspaceEntriesByKey}
      iconDataUri={context.projectIconByProjectViewKey.get(project.viewKey) ?? null}
      selectionEnabled={context.selectionEnabled}
      activeWorkspaceSelection={activeWorkspaceSelection}
      showShortcutBadges={context.showShortcutBadges}
      shortcutIndexByWorkspaceKey={context.shortcutIndexByWorkspaceKey}
      hostBadgeByServerId={context.hostBadgeByServerId}
      autoHostLabelProjectKeys={context.autoHostLabelProjectKeys}
      hostLabelByServerId={context.hostLabelByServerId}
      projectNameCueByViewKey={context.projectNameCueByViewKey}
      preferredServerIds={context.preferredServerIdsByProjectViewKey.get(project.viewKey)}
      onToggleWorkspacePin={context.onToggleWorkspacePin}
      onWorkspacePress={context.onWorkspacePress}
      sortable={sortable}
    />
  );
}

function ProjectList({
  projects,
  context,
  onReorder,
}: {
  projects: SidebarProjectEntry[];
  context: ListContext;
  onReorder: (projects: SidebarProjectEntry[]) => void;
}) {
  const renderProject = useCallback(
    (project: SidebarProjectEntry, sortable: SortableItemProps) => (
      <ProjectBlockItem
        key={project.viewKey}
        project={project}
        context={context}
        sortable={sortable}
      />
    ),
    [context],
  );
  return (
    <div className="flex flex-col px-2" data-testid="sidebar-project-list">
      <SortableList
        items={projects}
        getId={projectKeyOf}
        onReorder={onReorder}
        render={renderProject}
      />
    </div>
  );
}

export interface SidebarWorkspaceListProps {
  chiefWorkspaces: SidebarWorkspacePlacement[];
  pinnedWorkspaces: SidebarWorkspacePlacement[];
  activeStatusGroups: StatusGroupModel[];
  doneProjects: SidebarProjectEntry[];
  projectIconTargets: SidebarProjectIconTarget[];
  allProjects: SidebarProjectEntry[];
  projects: SidebarProjectEntry[];
  hasProjectsBeforeFilter: boolean;
  hasActiveProjectFilter: boolean;
  workspaceEntriesByKey: ReadonlyMap<string, SidebarWorkspaceEntry>;
  shortcutIndexByWorkspaceKey: Map<string, number>;
  onWorkspacePress?: () => void;
  onAddProject?: () => void;
  onImportSession?: () => void;
}

function useSidebarOrdering() {
  const getProjectOrder = useSidebarOrderStore((state) => state.getProjectOrder);
  const setProjectOrder = useSidebarOrderStore((state) => state.setProjectOrder);
  const getPinnedWorkspaceOrder = useSidebarOrderStore((state) => state.getPinnedWorkspaceOrder);
  const setPinnedWorkspaceOrder = useSidebarOrderStore((state) => state.setPinnedWorkspaceOrder);
  const reorder = useCallback(
    (currentOrder: string[], reorderedVisibleKeys: string[], save: (order: string[]) => void) => {
      if (!hasVisibleOrderChanged({ currentOrder, reorderedVisibleKeys })) return;
      save(mergeWithRemainder({ currentOrder, reorderedVisibleKeys }));
    },
    [],
  );
  const onProjectReorder = useCallback(
    (reordered: SidebarProjectEntry[]) =>
      reorder(getProjectOrder(), reordered.map(projectKeyOf), setProjectOrder),
    [getProjectOrder, reorder, setProjectOrder],
  );
  const onPinnedReorder = useCallback(
    (reordered: SidebarWorkspaceEntry[]) =>
      reorder(getPinnedWorkspaceOrder(), reordered.map(workspaceKeyOf), setPinnedWorkspaceOrder),
    [getPinnedWorkspaceOrder, reorder, setPinnedWorkspaceOrder],
  );
  return { onProjectReorder, onPinnedReorder };
}

/** The per-host lookups every row reads, built once for the list. */
function useHostLookups(projects: SidebarProjectEntry[]) {
  const hosts = useHosts();
  const rowItems = useSidebarRowItems();
  const hostLabelByServerId = useMemo(
    () => new Map(hosts.map((host) => [host.serverId, host.label.trim() || host.serverId])),
    [hosts],
  );
  const serverIds = useMemo(() => hosts.map((host) => host.serverId), [hosts]);
  const hostConnectionStatusByServerId = useHostRuntimeConnectionStatuses(serverIds);
  const localServerId = useLocalDaemonServerId();
  const defaultHostByProject = useSettings((settings) => settings.defaultHostByProject);
  const preferredRef = useRef(new Map<string, string[]>());
  const preferredServerIdsByProjectViewKey = useMemo(() => {
    const next = buildPreferredServerIdsByProjectViewKey({
      projects,
      defaultHostByProject,
      hostConnectionStatusByServerId,
      localServerId,
      previous: preferredRef.current,
    });
    if (isSamePreferredServerIds(preferredRef.current, next)) return preferredRef.current;
    preferredRef.current = next;
    return next;
  }, [projects, defaultHostByProject, hostConnectionStatusByServerId, localServerId]);
  return {
    hostLabelByServerId,
    hostBadgeByServerId: useHostBadges({ enabled: rowItems.host }),
    preferredServerIdsByProjectViewKey,
  };
}

function resolveWorkspaceEntries(
  placements: SidebarWorkspacePlacement[],
  entriesByKey: ReadonlyMap<string, SidebarWorkspaceEntry>,
): SidebarWorkspaceEntry[] {
  return placements.flatMap((placement) => {
    const entry = entriesByKey.get(placement.workspaceKey);
    return entry ? [entry] : [];
  });
}

/**
 * Asymmetric flat sidebar: Chief at top (without an enclosing project header),
 * Pinned workspaces, the Workspaces header, active status buckets, and idle
 * Project blocks (omitting empty or all-active projects).
 */
export function SidebarWorkspaceList({
  chiefWorkspaces,
  pinnedWorkspaces,
  activeStatusGroups,
  doneProjects,
  projectIconTargets,
  allProjects,
  projects,
  hasProjectsBeforeFilter,
  hasActiveProjectFilter,
  workspaceEntriesByKey,
  shortcutIndexByWorkspaceKey,
  onWorkspacePress,
  onAddProject,
  onImportSession,
}: SidebarWorkspaceListProps) {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  const showShortcutBadges = useShowShortcutBadges();
  const groupMode = useSidebarViewStore((state) => state.groupMode);
  const lookups = useHostLookups(allProjects);
  const autoHostLabelProjectKeys = useMemo(
    () =>
      new Set(allProjects.filter(shouldShowProjectHostLabels).map((project) => project.viewKey)),
    [allProjects],
  );
  const { hostLabelByServerId } = lookups;
  const projectNameCueByViewKey = useMemo(
    () => buildProjectRowCues({ projects: allProjects, hostLabelByServerId }),
    [allProjects, hostLabelByServerId],
  );
  const onToggleWorkspacePin = useSidebarWorkspacePinController();
  const projectIconByProjectViewKey = useProjectIcons({ projects: projectIconTargets });
  const hasActiveLabelFilter = useSidebarViewStore((state) =>
    hasActiveSidebarLabelFilter(state.labelFilter),
  );
  const { onProjectReorder, onPinnedReorder } = useSidebarOrdering();
  const selectionEnabled = parseHostWorkspaceRouteFromPathname(pathname) !== null;
  const pickerHostId = useProjectPickerHost()?.serverId;
  const handleNewWorkspace = useCallback(() => {
    onWorkspacePress?.();
    router.push(buildNewWorkspaceRoute({ serverId: pickerHostId }));
  }, [onWorkspacePress, pickerHostId]);

  const context = useMemo<ListContext>(
    () => ({
      ...lookups,
      workspaceEntriesByKey,
      projectIconByProjectViewKey,
      shortcutIndexByWorkspaceKey,
      showShortcutBadges,
      autoHostLabelProjectKeys,
      projectNameCueByViewKey,
      onToggleWorkspacePin,
      onWorkspacePress,
      selectionEnabled,
    }),
    [
      autoHostLabelProjectKeys,
      lookups,
      onToggleWorkspacePin,
      onWorkspacePress,
      projectIconByProjectViewKey,
      projectNameCueByViewKey,
      selectionEnabled,
      shortcutIndexByWorkspaceKey,
      showShortcutBadges,
      workspaceEntriesByKey,
    ],
  );

  const chiefEntries = useMemo(
    () => resolveWorkspaceEntries(chiefWorkspaces, workspaceEntriesByKey),
    [chiefWorkspaces, workspaceEntriesByKey],
  );
  const pinnedEntries = useMemo(
    () => resolveWorkspaceEntries(pinnedWorkspaces, workspaceEntriesByKey),
    [pinnedWorkspaces, workspaceEntriesByKey],
  );

  const nonHomeAllProjects = useMemo(
    () => allProjects.filter((project) => !isHomeProjectViewKey(project.viewKey)),
    [allProjects],
  );
  const nonHomeFilteredProjects = useMemo(
    () => projects.filter((project) => !isHomeProjectViewKey(project.viewKey)),
    [projects],
  );
  const hasNonHomeProjectsBeforeFilter = hasProjectsBeforeFilter && nonHomeAllProjects.length > 0;
  const hasAnyNonHomeWorkspacesBeforeFilter = nonHomeAllProjects.some(
    (project) => project.workspaces.length > 0,
  );
  const hasAnyRenderedWorkspace =
    pinnedEntries.length > 0 || activeStatusGroups.length > 0 || doneProjects.length > 0;
  const filteredOutExistingWorkspaces =
    !hasAnyRenderedWorkspace &&
    hasAnyNonHomeWorkspacesBeforeFilter &&
    (hasActiveLabelFilter || hasActiveProjectFilter || nonHomeFilteredProjects.length === 0);

  let body: ReactNode;
  if (!hasNonHomeProjectsBeforeFilter) {
    body = (
      <SidebarProjectEmptyState onAddProject={onAddProject} onImportSession={onImportSession} />
    );
  } else if (filteredOutExistingWorkspaces) {
    body = <SidebarFilterEmptyState />;
  } else if (!hasAnyRenderedWorkspace) {
    body = <SidebarWorkspacesEmptyState onNewWorkspace={handleNewWorkspace} />;
  } else {
    body = (
      <>
        {activeStatusGroups.length > 0 ? (
          <div className="flex flex-col px-2" data-testid="sidebar-status-list">
            {activeStatusGroups.map((group) => (
              <StatusGroup key={group.bucket} group={group} context={context} />
            ))}
          </div>
        ) : null}
        {doneProjects.length > 0 ? (
          <div data-testid="sidebar-done-section">
            {groupMode === "mixed" ? (
              <div className="px-2">
                <SidebarGroupLabel data-testid="sidebar-done-section-header">
                  {t("sidebar.done.title")}
                </SidebarGroupLabel>
              </div>
            ) : null}
            <ProjectList projects={doneProjects} context={context} onReorder={onProjectReorder} />
          </div>
        ) : null}
      </>
    );
  }

  return (
    <>
      <div className="px-2">
        <ChiefSection workspaces={chiefEntries} context={context} />
        <PinnedSection workspaces={pinnedEntries} context={context} onReorder={onPinnedReorder} />
      </div>
      <WorkspacesSectionHeader />
      {body}
    </>
  );
}
