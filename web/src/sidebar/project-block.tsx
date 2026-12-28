import { memo, useCallback, useMemo, useState } from "react";
import { EllipsisVertical, Plus, Settings, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { isHomeProjectViewKey } from "@/chief/home-workspace";
import { useToast } from "@/contexts/toast-context";
import type { HostBadgeModel } from "@/hosts/appearance";
import { useShortcutKeys } from "@/hooks/use-shortcut-keys";
import type { ToggleSidebarWorkspacePin } from "@/sidebar/use-sidebar-workspace-pin";
import {
  resolveProjectHostBadge,
  type SidebarProjectEntry,
  type SidebarWorkspaceEntry,
  type SidebarWorkspacePlacement,
} from "@/sidebar/use-sidebar-workspaces-list";
import { removeProjectFromHosts } from "@/projects/project-remove";
import { ProjectRemoveModal } from "@/projects/project-remove-modal";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import type { ActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { confirmDialog } from "@/utils/confirm-dialog";
import { NO_PROJECT_VIEW_KEY } from "@/projects/workspace-structure";
import { buildNewWorkspaceRoute, buildProjectSettingsRoute } from "@/utils/host-routes";
import { buildProjectRowPathLines } from "@/sidebar/project-row-cue";
import {
  buildProjectWorkspaceRoute,
  buildSidebarProjectRowModel,
  type SidebarProjectHostTarget,
} from "@/sidebar/project-row-model";
import { router } from "@/platform/navigation";
import { cn } from "cn";
import { contextMenuKit, dropdownMenuKit, type MenuKit } from "@/widgets/menu-kit";
import { Shortcut } from "@/widgets/shortcut";
import type { SortableItemProps } from "@/widgets/sortable-list";
import { ContextMenu, ContextMenuContent, ContextMenuTrigger } from "@/ui/context-menu";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "@/ui/dropdown-menu";
import { SidebarMenu, SidebarMenuAction, SidebarMenuButton, SidebarMenuItem } from "@/ui/sidebar";
import { Spinner } from "@/ui/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import {
  InfoHoverCard,
  InfoHoverCardContent,
  InfoHoverCardTrigger,
} from "@/widgets/info-hover-card";
import { ProjectLeadingVisual } from "@/sidebar/status-visuals";
import { WorkspaceRow } from "@/sidebar/workspace-row";

export function isWorkspaceSelected(input: {
  selection: ActiveWorkspaceSelection | null;
  serverId: string | null;
  workspaceId: string;
  enabled: boolean;
}): boolean {
  return (
    input.enabled &&
    input.selection?.serverId === input.serverId &&
    input.selection.workspaceId === input.workspaceId
  );
}

function ProjectMenuItems({
  kit,
  projectViewKey,
  settingsTarget,
  onRemoveProject,
  isRemoving,
}: {
  kit: MenuKit;
  projectViewKey: string;
  settingsTarget: { serverId: string; projectId: string } | null;
  onRemoveProject: () => void;
  isRemoving: boolean;
}) {
  const { t } = useTranslation();
  const openSettings = useCallback(() => {
    if (settingsTarget)
      router.navigate(buildProjectSettingsRoute(settingsTarget.serverId, settingsTarget.projectId));
  }, [settingsTarget]);
  return (
    <>
      {settingsTarget ? (
        <kit.Item
          onSelect={openSettings}
          data-testid={`sidebar-project-menu-open-settings-${projectViewKey}`}
        >
          <Settings />
          {t("sidebar.project.actions.openSettings")}
        </kit.Item>
      ) : null}
      <kit.Item
        onSelect={onRemoveProject}
        disabled={isRemoving}
        data-testid={`sidebar-project-menu-remove-${projectViewKey}`}
      >
        {isRemoving ? <Spinner /> : <Trash2 />}
        {isRemoving ? t("sidebar.project.actions.removing") : t("sidebar.project.actions.remove")}
      </kit.Item>
    </>
  );
}

function NewWorkspaceAction({
  projectViewKey,
  displayName,
  showShortcutHint,
  besideKebab,
  onPress,
}: {
  projectViewKey: string;
  displayName: string;
  showShortcutHint: boolean;
  besideKebab: boolean;
  onPress: () => void;
}) {
  const { t } = useTranslation();
  const keys = useShortcutKeys("new-worktree");
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <SidebarMenuAction
          showOnHover
          aria-label={t("sidebar.workspace.actions.createWorkspaceFor", {
            projectName: displayName,
          })}
          data-testid={`sidebar-project-new-worktree-${projectViewKey}`}
          // Hover-revealed: not a Tab stop (docs/hover.md).
          tabIndex={-1}
          // SidebarMenuAction holds one slot at the row's end; a second action sits one slot in.
          className={besideKebab ? "right-7" : undefined}
          onClick={onPress}
        >
          <Plus />
        </SidebarMenuAction>
      </TooltipTrigger>
      <TooltipContent side="bottom">
        {t("sidebar.workspace.actions.newWorkspace")}
        {showShortcutHint ? <Shortcut chord={keys} /> : null}
      </TooltipContent>
    </Tooltip>
  );
}

interface ProjectHeaderRowProps {
  project: SidebarProjectEntry;
  displayName: string;
  nameCue: string | null;
  iconDataUri: string | null;
  hostLabelByServerId: ReadonlyMap<string, string>;
  worktreeTarget: SidebarProjectHostTarget | null;
  isProjectActive: boolean;
  onWorkspacePress?: () => void;
  isRemoving: boolean;
  onRemoveProject?: () => void;
  sortable?: SortableItemProps;
}

function ProjectHeaderRow({
  project,
  displayName,
  nameCue,
  iconDataUri,
  hostLabelByServerId,
  worktreeTarget,
  isProjectActive,
  onWorkspacePress,
  isRemoving,
  onRemoveProject,
  sortable,
}: ProjectHeaderRowProps) {
  const { t } = useTranslation();
  const [menuOpen, setMenuOpen] = useState(false);
  const settingsTarget = project.hosts[0] ?? null;
  const pathLines = useMemo(
    () => buildProjectRowPathLines({ project, hostLabelByServerId }),
    [project, hostLabelByServerId],
  );
  const beginWorkspaceSetup = useCallback(() => {
    if (project.viewKey === NO_PROJECT_VIEW_KEY) {
      onWorkspacePress?.();
      router.navigate(
        buildNewWorkspaceRoute({ serverId: project.workspaces[0]?.serverId, noProject: true }),
      );
      return;
    }
    if (!worktreeTarget) return;
    onWorkspacePress?.();
    router.navigate(buildProjectWorkspaceRoute(worktreeTarget, displayName));
  }, [displayName, onWorkspacePress, project.viewKey, project.workspaces, worktreeTarget]);

  const canCreate = !!worktreeTarget || project.viewKey === NO_PROJECT_VIEW_KEY;
  const actionCount = (canCreate ? 1 : 0) + (onRemoveProject ? 1 : 0);
  const row = (
    <SidebarMenuButton
      ref={sortable?.handle.ref}
      {...sortable?.handle.listeners}
      data-testid={`sidebar-project-row-${project.viewKey}`}
      className={cn(
        // Room for both actions; shadcn's menu button keeps room for one.
        actionCount > 1 && "group-has-data-[sidebar=menu-action]/menu-item:pr-14",
        sortable?.isDragging && "bg-sidebar shadow-md",
      )}
    >
      <ProjectLeadingVisual
        displayName={displayName}
        iconDataUri={iconDataUri}
        projectViewKey={project.viewKey}
        isArchiving={isRemoving}
      />
      <InfoHoverCard>
        <InfoHoverCardTrigger>
          <span className="flex min-w-0 flex-1 items-center gap-1.5">
            <span className="truncate font-medium">{displayName}</span>
            {nameCue ? (
              <span
                className="truncate text-xs leading-[14px] text-muted-foreground"
                data-testid={`sidebar-project-name-cue-${project.viewKey}`}
              >
                {nameCue}
              </span>
            ) : null}
          </span>
        </InfoHoverCardTrigger>
        {/* Keep the path hint out of a drag's pointer path through the workspace rows below. */}
        <InfoHoverCardContent side="bottom" align="start" readOnly>
          <span className="flex flex-col" data-testid={`sidebar-project-path-${project.viewKey}`}>
            {pathLines.map((line) => (
              <span key={line.serverId} className="line-clamp-2 break-all">
                {line.text}
              </span>
            ))}
          </span>
        </InfoHoverCardContent>
      </InfoHoverCard>
    </SidebarMenuButton>
  );

  const rowWithContextMenu = onRemoveProject ? (
    <ContextMenu>
      <ContextMenuTrigger asChild>{row}</ContextMenuTrigger>
      <ContextMenuContent
        className="w-[220px]"
        data-testid={`sidebar-project-context-menu-${project.viewKey}`}
      >
        <ProjectMenuItems
          kit={contextMenuKit}
          projectViewKey={project.viewKey}
          settingsTarget={settingsTarget}
          onRemoveProject={onRemoveProject}
          isRemoving={isRemoving}
        />
      </ContextMenuContent>
    </ContextMenu>
  ) : (
    row
  );

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        {rowWithContextMenu}
        {canCreate ? (
          <NewWorkspaceAction
            projectViewKey={project.viewKey}
            displayName={displayName}
            showShortcutHint={isProjectActive}
            besideKebab={onRemoveProject !== undefined}
            onPress={beginWorkspaceSetup}
          />
        ) : null}
        {onRemoveProject ? (
          <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
            <DropdownMenuTrigger asChild>
              <SidebarMenuAction
                showOnHover
                aria-label={t("sidebar.project.actions.menu")}
                data-testid={`sidebar-project-kebab-${project.viewKey}`}
              >
                <EllipsisVertical />
              </SidebarMenuAction>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-[220px]">
              <ProjectMenuItems
                kit={dropdownMenuKit}
                projectViewKey={project.viewKey}
                settingsTarget={settingsTarget}
                onRemoveProject={onRemoveProject}
                isRemoving={isRemoving}
              />
            </DropdownMenuContent>
          </DropdownMenu>
        ) : null}
      </SidebarMenuItem>
    </SidebarMenu>
  );
}

export interface ProjectBlockProps {
  project: SidebarProjectEntry;
  workspaceEntriesByKey: ReadonlyMap<string, SidebarWorkspaceEntry>;
  iconDataUri: string | null;
  selectionEnabled: boolean;
  activeWorkspaceSelection: ActiveWorkspaceSelection | null;
  showShortcutBadges: boolean;
  shortcutIndexByWorkspaceKey: Map<string, number>;
  hostBadgeByServerId: ReadonlyMap<string, HostBadgeModel>;
  autoHostLabelProjectKeys: ReadonlySet<string>;
  hostLabelByServerId: ReadonlyMap<string, string>;
  projectNameCueByViewKey: ReadonlyMap<string, string>;
  preferredServerIds: readonly string[] | undefined;
  onToggleWorkspacePin: ToggleSidebarWorkspacePin;
  onWorkspacePress?: () => void;
  sortable?: SortableItemProps;
}

/** A project and its idle workspaces. */
export const ProjectBlock = memo(function ProjectBlock({
  project,
  workspaceEntriesByKey,
  iconDataUri,
  selectionEnabled,
  activeWorkspaceSelection,
  showShortcutBadges,
  shortcutIndexByWorkspaceKey,
  hostBadgeByServerId,
  autoHostLabelProjectKeys,
  hostLabelByServerId,
  projectNameCueByViewKey,
  preferredServerIds,
  onToggleWorkspacePin,
  onWorkspacePress,
  sortable,
}: ProjectBlockProps) {
  const { t } = useTranslation();
  const toast = useToast();
  const projectless = project.viewKey === NO_PROJECT_VIEW_KEY;
  const displayName = projectless ? t("newWorkspace.noProject") : project.projectName;
  const rowModel = useMemo(
    () => buildSidebarProjectRowModel({ project, preferredServerIds }),
    [project, preferredServerIds],
  );
  const isFixedActionRow = projectless || isHomeProjectViewKey(project.viewKey);
  const isProjectActive =
    selectionEnabled &&
    project.workspaces.some(
      (workspace) =>
        workspace.serverId === activeWorkspaceSelection?.serverId &&
        workspace.workspaceId === activeWorkspaceSelection.workspaceId,
    );
  const [isRemoving, setIsRemoving] = useState(false);
  const [removeModalOpen, setRemoveModalOpen] = useState(false);
  const closeRemoveModal = useCallback(() => setRemoveModalOpen(false), []);

  const removeTargets = project.hosts.map((host) => ({
    serverId: host.serverId,
    projectId: host.projectId,
  }));
  const removeProject = useCallback(() => {
    if (isRemoving) return;
    if (project.hosts.length > 1) {
      setRemoveModalOpen(true);
      return;
    }
    void (async () => {
      const confirmed = await confirmDialog({
        title: t("sidebar.project.confirmations.removeTitle"),
        message: t("sidebar.project.confirmations.removeMessage", {
          projectName: displayName,
        }),
        confirmLabel: t("sidebar.project.confirmations.removeConfirm"),
        cancelLabel: t("sidebar.project.confirmations.cancel"),
        destructive: true,
      });
      if (!confirmed) return;
      setIsRemoving(true);
      try {
        const outcome = await removeProjectFromHosts({
          targets: removeTargets,
          getDaemonConnection: (serverId) =>
            getHostRuntimeStore().getDaemonConnection(serverId)?.workspaceGit ?? null,
        });
        if (outcome.kind === "host_disconnected")
          toast.error(t("sidebar.project.toasts.hostDisconnected"));
        else if (outcome.kind === "failed") toast.error(t("sidebar.project.toasts.removeFailed"));
      } catch (error) {
        toast.error(
          error instanceof Error ? error.message : t("sidebar.project.toasts.removeFailed"),
        );
      } finally {
        setIsRemoving(false);
      }
    })();
  }, [displayName, isRemoving, project.hosts, removeTargets, t, toast]);

  const renderWorkspace = useCallback(
    (item: SidebarWorkspacePlacement) => {
      const entry = workspaceEntriesByKey.get(item.workspaceKey);
      if (!entry) return null;
      return (
        <WorkspaceRow
          key={item.workspaceKey}
          workspace={entry}
          hostBadge={resolveProjectHostBadge({
            badge: hostBadgeByServerId.get(item.serverId),
            showAutoLabel: autoHostLabelProjectKeys.has(item.projectViewKey),
          })}
          selected={isWorkspaceSelected({
            selection: activeWorkspaceSelection,
            serverId: item.serverId,
            workspaceId: item.workspaceId,
            enabled: selectionEnabled,
          })}
          shortcutNumber={shortcutIndexByWorkspaceKey.get(item.workspaceKey) ?? null}
          showShortcutBadge={showShortcutBadges}
          canCopyBranchName={project.projectKind === "git"}
          canPin
          onToggleWorkspacePin={onToggleWorkspacePin}
          onWorkspacePress={onWorkspacePress}
        />
      );
    },
    [
      activeWorkspaceSelection,
      autoHostLabelProjectKeys,
      hostBadgeByServerId,
      onToggleWorkspacePin,
      onWorkspacePress,
      project.projectKind,
      selectionEnabled,
      shortcutIndexByWorkspaceKey,
      showShortcutBadges,
      workspaceEntriesByKey,
    ],
  );

  return (
    <div
      ref={sortable?.nodeRef}
      style={sortable?.style}
      role="group"
      aria-label={displayName}
      // The gap to the next project belongs to a block that has rows under its header.
      className={cn("flex flex-col", project.workspaces.length > 0 && "pb-3")}
    >
      <ProjectHeaderRow
        project={project}
        displayName={displayName}
        nameCue={projectNameCueByViewKey.get(project.viewKey) ?? null}
        iconDataUri={iconDataUri}
        hostLabelByServerId={hostLabelByServerId}
        worktreeTarget={
          !isFixedActionRow && rowModel.trailingAction.kind === "new_workspace"
            ? rowModel.trailingAction.target
            : null
        }
        isProjectActive={isProjectActive}
        onWorkspacePress={onWorkspacePress}
        isRemoving={isRemoving}
        onRemoveProject={isFixedActionRow ? undefined : removeProject}
        sortable={sortable}
      />
      {project.workspaces.length > 0 ? (
        <SidebarMenu data-testid={`sidebar-workspace-list-${project.viewKey}`}>
          {project.workspaces.map(renderWorkspace)}
        </SidebarMenu>
      ) : null}
      {project.hosts.length > 1 ? (
        <ProjectRemoveModal
          visible={removeModalOpen}
          projectName={displayName}
          projectViewKey={project.viewKey}
          hosts={project.hosts}
          onClose={closeRemoveModal}
        />
      ) : null}
    </div>
  );
});
