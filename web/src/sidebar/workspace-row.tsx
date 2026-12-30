import { memo, useCallback, useMemo, useState, type ComponentProps, type MouseEvent } from "react";
import {
  Archive,
  CheckSquare,
  Circle,
  CircleCheck,
  Copy,
  EllipsisVertical,
  GitBranch,
  Pin,
  PinOff,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { isHomeWorkspace } from "@/chief/home-workspace";
import {
  resolveSidebarWorkspaceAccessibilityLabel,
  resolveSidebarWorkspacePrimaryLabel,
} from "@/sidebar/sidebar-workspace-title";
import {
  selectWorkspaceServiceSummary,
  workspaceServiceLabelKey,
} from "@/sidebar/workspace-meta-row/service-summary";
import {
  BRANCH_RENAME_BLOCK_REASON_KEYS,
  getBranchRenameGuard,
} from "@/workspace/branch-rename-guard";
import { WorkspaceRenameModal } from "@/workspace/workspace-rename-modal";
import { useToast } from "@/contexts/toast-context";
import { getForgePresentation, normalizeForge } from "@/git/forge";
import {
  toWorktreeArchiveRisk,
  shouldWaitForWorktreeArchiveRisk,
} from "@/git/worktree-archive-warning";
import { useCheckoutStatusQuery } from "@/git/use-status-query";
import type { HostBadgeModel } from "@/hosts/appearance";
import { useAppSettings } from "@/hooks/use-settings";
import { useShortcutKeys } from "@/hooks/use-shortcut-keys";
import type { ToggleSidebarWorkspacePin } from "@/sidebar/use-sidebar-workspace-pin";
import type { SidebarWorkspaceEntry } from "@/sidebar/use-sidebar-workspaces-list";
import { useWorkspaceClipboardActions } from "@/hooks/use-workspace-clipboard-actions";
import { useWorkspaceReadState } from "@/sidebar/use-workspace-read-state";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useHostRuntimeConnectionStatus } from "@/runtime/host-runtime";
import { navigateToWorkspace } from "@/stores/navigation-active-workspace-store";
import type { ShortcutKey } from "@/lib/format-shortcut";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { redirectIfArchivingActiveWorkspace } from "@/sidebar/workspace-archive-redirect";
import { useWorkspaceLabelDefinitions } from "@/workspace-labels";
import { useWorkspaceArchive } from "@/workspace/use-workspace-archive";
import {
  useIsSidebarSelectionMode,
  useIsWorkspaceBulkSelected,
  useSidebarSelectionStore,
} from "@/sidebar-selection/internal/selection-store";
import { useWorkspaceSelectionPress } from "@/sidebar-selection/internal/workspace-selection-press";
import { Checkbox } from "@/ui/checkbox";
import { cn } from "cn";
import { contextMenuKit, dropdownMenuKit, type MenuKit } from "@/widgets/menu-kit";
import type { SortableItemProps } from "@/widgets/sortable-list";
import { Shortcut } from "@/widgets/shortcut";
import { ContextMenu, ContextMenuContent, ContextMenuTrigger } from "@/ui/context-menu";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "@/ui/dropdown-menu";
import {
  SidebarMenuAction,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/ui/sidebar";
import { Kbd } from "@/ui/kbd";
import { Spinner } from "@/ui/spinner";
import {
  useWorkspaceMetaRowItems,
  WorkspaceMetaRow,
  WorkspaceTrailingContent,
} from "@/sidebar/meta-row";
import { ProjectStatusIndicator, WorkspaceStatusIndicator } from "@/sidebar/status-visuals";
import { WorkspaceLabelsSubmenu } from "@/sidebar/workspace-labels-menu";
import { WorkspaceHoverCard } from "@/sidebar/workspace-hover-card";

const NO_LABELS: readonly string[] = [];

interface WorkspaceMenuActions {
  workspace: SidebarWorkspaceEntry;
  onCopyPath: () => void;
  onCopyBranchName?: () => void;
  renameBranch?: {
    disabledReason: string | null;
    onSelect: () => void;
  };
  onMarkAsRead?: () => void;
  onMarkAsUnread?: () => void;
  isPinned: boolean;
  onTogglePin?: () => void;
  showLabels: boolean;
  onSelect?: () => void;
  onArchive?: () => void;
  isArchiving: boolean;
  isArchiveRiskLoading: boolean;
  archiveShortcutKeys: ShortcutKey[][] | null;
}

function WorkspaceRenameBranchMenuItem({
  kit,
  workspaceKey,
  renameBranch,
}: {
  kit: MenuKit;
  workspaceKey: string;
  renameBranch: NonNullable<WorkspaceMenuActions["renameBranch"]>;
}) {
  const { t } = useTranslation();
  const disabledReason = renameBranch.disabledReason;
  return (
    <kit.Item
      disabled={disabledReason !== null}
      onSelect={disabledReason === null ? renameBranch.onSelect : undefined}
      title={disabledReason ?? undefined}
      data-testid={`sidebar-workspace-menu-rename-${workspaceKey}`}
      className={disabledReason ? "h-auto items-start py-1.5" : undefined}
    >
      <GitBranch className={disabledReason ? "mt-0.5" : undefined} />
      <span className="flex min-w-0 flex-1 flex-col">
        <span>{t("sidebar.workspace.actions.rename")}</span>
        {disabledReason ? (
          <span
            className="text-xs leading-snug font-normal whitespace-normal text-muted-foreground"
            data-testid={`sidebar-workspace-menu-rename-reason-${workspaceKey}`}
          >
            {disabledReason}
          </span>
        ) : null}
      </span>
    </kit.Item>
  );
}

/** The workspace actions, shared by the kebab menu and the right-click menu. */
function WorkspaceMenuItems({ kit, actions }: { kit: MenuKit; actions: WorkspaceMenuActions }) {
  const { t } = useTranslation();
  const key = actions.workspace.workspaceKey;
  let archiveActionLabel = t("sidebar.workspace.actions.archive");
  if (actions.isArchiving) archiveActionLabel = t("sidebar.workspace.actions.archiving");
  else if (actions.isArchiveRiskLoading) {
    archiveActionLabel = t("sidebar.workspace.actions.checkingArchiveRisk");
  }
  return (
    <>
      <kit.Item
        onSelect={actions.onCopyPath}
        data-testid={`sidebar-workspace-menu-copy-path-${key}`}
      >
        <Copy />
        {t("sidebar.workspace.actions.copyPath")}
      </kit.Item>
      {actions.onCopyBranchName ? (
        <kit.Item
          onSelect={actions.onCopyBranchName}
          data-testid={`sidebar-workspace-menu-copy-branch-name-${key}`}
        >
          <Copy />
          {t("sidebar.workspace.actions.copyBranchName")}
        </kit.Item>
      ) : null}
      {actions.renameBranch ? (
        <WorkspaceRenameBranchMenuItem
          kit={kit}
          workspaceKey={key}
          renameBranch={actions.renameBranch}
        />
      ) : null}
      {actions.onMarkAsRead ? (
        <kit.Item
          onSelect={actions.onMarkAsRead}
          data-testid={`sidebar-workspace-menu-mark-as-read-${key}`}
        >
          <CircleCheck />
          Mark as read
        </kit.Item>
      ) : null}
      {actions.onMarkAsUnread ? (
        <kit.Item
          onSelect={actions.onMarkAsUnread}
          data-testid={`sidebar-workspace-menu-mark-as-unread-${key}`}
        >
          <Circle />
          Mark as unread
        </kit.Item>
      ) : null}
      {actions.onTogglePin ? (
        <kit.Item onSelect={actions.onTogglePin} data-testid={`sidebar-workspace-menu-pin-${key}`}>
          {actions.isPinned ? <PinOff /> : <Pin />}
          {actions.isPinned
            ? t("sidebar.workspace.actions.unpin")
            : t("sidebar.workspace.actions.pin")}
        </kit.Item>
      ) : null}
      {actions.showLabels ? (
        <WorkspaceLabelsSubmenu
          kit={kit}
          serverId={actions.workspace.serverId}
          workspaceId={actions.workspace.workspaceId}
          assignedLabels={actions.workspace.labels ?? NO_LABELS}
          testId={`sidebar-workspace-menu-labels-${key}`}
        />
      ) : null}
      {actions.onSelect ? (
        <kit.Item onSelect={actions.onSelect} data-testid={`sidebar-workspace-menu-select-${key}`}>
          <CheckSquare />
          {t("sidebar.workspace.actions.select")}
        </kit.Item>
      ) : null}
      {actions.onArchive ? (
        <kit.Item
          onSelect={actions.onArchive}
          disabled={actions.isArchiving || actions.isArchiveRiskLoading}
          data-testid={`sidebar-workspace-menu-archive-${key}`}
        >
          {actions.isArchiving ? <Spinner /> : <Archive />}
          {archiveActionLabel}
          {actions.archiveShortcutKeys && !actions.isArchiving && !actions.isArchiveRiskLoading ? (
            <span className="ml-auto">
              <Shortcut chord={actions.archiveShortcutKeys} />
            </span>
          ) : null}
        </kit.Item>
      ) : null}
    </>
  );
}

export interface WorkspaceRowProps {
  workspace: SidebarWorkspaceEntry;
  hostBadge?: HostBadgeModel | null;
  leadingProjectName?: string | null;
  leadingProjectNameCue?: string | null;
  leadingProjectIconDataUri?: string | null;
  selected: boolean;
  shortcutNumber: number | null;
  showShortcutBadge: boolean;
  canCopyBranchName: boolean;
  canPin: boolean;
  onToggleWorkspacePin: ToggleSidebarWorkspacePin;
  reserveIdleStatusIndicatorSpace?: boolean;
  isCreating?: boolean;
  onWorkspacePress?: () => void;
  /** Present when the row sits in a reorderable list. */
  sortable?: SortableItemProps;
}

function isPlainLeftClick(event: MouseEvent) {
  return event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey;
}

type EventHandler = (event: unknown) => void;

/** Adds the drag listeners to the anchor's props, running both when Radix already set the same handler. */
function withDragListeners(
  props: ComponentProps<"a">,
  listeners: Record<string, unknown> | undefined,
): ComponentProps<"a"> {
  if (!listeners) return props;
  const merged: Record<string, unknown> = { ...props };
  for (const [name, listener] of Object.entries(listeners)) {
    const own = merged[name];
    merged[name] =
      typeof own === "function"
        ? (event: unknown) => {
            (own as EventHandler)(event);
            (listener as EventHandler)(event);
          }
        : listener;
  }
  return merged;
}

function errorMessage(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

function useRowArchive(workspace: SidebarWorkspaceEntry, selected: boolean, riskMenuOpen: boolean) {
  const [isHiding, setIsHiding] = useState(false);
  const { status, isFetching, isError } = useCheckoutStatusQuery({
    serverId: workspace.serverId,
    cwd: workspace.workspaceDirectory,
    enabled: riskMenuOpen && workspace.workspaceKind === "worktree",
  });
  const isArchiveRiskLoading =
    workspace.workspaceKind === "worktree" && shouldWaitForWorktreeArchiveRisk(isFetching);
  const isArchiving = workspace.archivingAt !== null || isHiding;
  const archiveRisk = toWorktreeArchiveRisk({
    archiveHasUncommittedChanges: isError
      ? workspace.archiveHasUncommittedChanges
      : (status?.isDirty ?? workspace.archiveHasUncommittedChanges),
    archiveUnpushedCommitCount: isError
      ? null
      : (status?.aheadOfOrigin ?? workspace.archiveUnpushedCommitCount),
    diffStat: workspace.diffStat,
  });
  const archiveController = useWorkspaceArchive({
    serverId: workspace.serverId,
    workspaceId: workspace.workspaceId,
    workspaceKind: workspace.workspaceKind,
    path: workspace.workspaceDirectory,
    name: workspace.name,
    ...archiveRisk,
    onArchiveStarted: () =>
      redirectIfArchivingActiveWorkspace({
        serverId: workspace.serverId,
        workspaceId: workspace.workspaceId,
        activeWorkspaceSelection: selected
          ? { serverId: workspace.serverId, workspaceId: workspace.workspaceId }
          : null,
      }),
    onSetHiding: setIsHiding,
  });
  const archive = useCallback(() => {
    if (!isArchiving) archiveController.archive();
  }, [archiveController, isArchiving]);
  return { archive, isArchiving, isArchiveRiskLoading };
}

/** Everything the kebab and right-click menus offer for a row. */
function useWorkspaceMenuActions({
  workspace,
  selected,
  canCopyBranchName,
  canPin,
  onToggleWorkspacePin,
  openRename,
  archiveRiskMenuOpen,
}: {
  workspace: SidebarWorkspaceEntry;
  selected: boolean;
  canCopyBranchName: boolean;
  canPin: boolean;
  onToggleWorkspacePin: ToggleSidebarWorkspacePin;
  openRename: () => void;
  archiveRiskMenuOpen: boolean;
}): WorkspaceMenuActions {
  const { t } = useTranslation();
  const toast = useToast();
  const isFixedActionRow = isHomeWorkspace(workspace);
  const { archive, isArchiving, isArchiveRiskLoading } = useRowArchive(
    workspace,
    selected,
    archiveRiskMenuOpen,
  );
  const archiveShortcutKeys = useShortcutKeys("archive-workspace");
  const clipboard = useWorkspaceClipboardActions();
  const { hasClearableAttention, canMarkUnread, clearAttention, markUnread } =
    useWorkspaceReadState({
      serverId: workspace.serverId,
      workspaceId: workspace.workspaceId,
    });
  const copyPath = useCallback(() => clipboard.copyPath(workspace), [clipboard, workspace]);
  const copyBranchName = useCallback(
    () => clipboard.copyBranchName(workspace),
    [clipboard, workspace],
  );
  const markAsRead = useCallback(() => {
    clearAttention().catch((error: unknown) =>
      toast.error(errorMessage(error, "Failed to mark workspace as read")),
    );
  }, [clearAttention, toast]);
  const markAsUnread = useCallback(() => {
    markUnread().catch((error: unknown) =>
      toast.error(errorMessage(error, "Failed to mark workspace as unread")),
    );
  }, [markUnread, toast]);
  const togglePin = useCallback(
    () => onToggleWorkspacePin(workspace),
    [onToggleWorkspacePin, workspace],
  );
  const isSelectionMode = useIsSidebarSelectionMode();
  const selectWorkspace = useCallback(() => {
    useSidebarSelectionStore.getState().enter(workspace.workspaceKey);
  }, [workspace.workspaceKey]);
  const editable = !isFixedActionRow;
  const renameGuard = useMemo(
    () =>
      getBranchRenameGuard({
        isHome: isFixedActionRow,
        projectKind: workspace.projectKind,
        workspaceKind: workspace.workspaceKind,
        currentBranch: workspace.currentBranch,
        defaultBranch: workspace.defaultBranch,
        upstreamRef: workspace.upstreamRef,
        hasPullRequest: workspace.hasPullRequest,
      }),
    [
      isFixedActionRow,
      workspace.currentBranch,
      workspace.defaultBranch,
      workspace.hasPullRequest,
      workspace.projectKind,
      workspace.upstreamRef,
      workspace.workspaceKind,
    ],
  );
  const renameDisabledReason =
    renameGuard.visible && !renameGuard.allowed
      ? t(BRANCH_RENAME_BLOCK_REASON_KEYS[renameGuard.reason])
      : null;
  return useMemo(
    () => ({
      workspace,
      onCopyPath: copyPath,
      onCopyBranchName: canCopyBranchName ? copyBranchName : undefined,
      renameBranch: renameGuard.visible
        ? {
            disabledReason: renameDisabledReason,
            onSelect: openRename,
          }
        : undefined,
      onMarkAsRead: hasClearableAttention ? markAsRead : undefined,
      onMarkAsUnread: canMarkUnread ? markAsUnread : undefined,
      isPinned: workspace.pinnedAt != null && editable,
      onTogglePin: canPin && editable ? togglePin : undefined,
      showLabels: editable,
      onSelect: editable && !isSelectionMode ? selectWorkspace : undefined,
      onArchive: editable ? archive : undefined,
      isArchiving,
      isArchiveRiskLoading,
      archiveShortcutKeys: selected && editable ? archiveShortcutKeys : null,
    }),
    [
      archive,
      archiveShortcutKeys,
      canCopyBranchName,
      canMarkUnread,
      canPin,
      copyBranchName,
      copyPath,
      editable,
      hasClearableAttention,
      isArchiving,
      isArchiveRiskLoading,
      isSelectionMode,
      markAsRead,
      markAsUnread,
      openRename,
      renameDisabledReason,
      renameGuard.visible,
      selectWorkspace,
      selected,
      togglePin,
      workspace,
    ],
  );
}

function useRowAccessibilityLabel(
  workspace: SidebarWorkspaceEntry,
  leadingProjectName: string | null,
  hostBadge: HostBadgeModel | null,
): string {
  const { t } = useTranslation();
  const serviceSummary = selectWorkspaceServiceSummary(workspace.scripts);
  const prHint = workspace.prHint;
  return resolveSidebarWorkspaceAccessibilityLabel({
    workspace,
    leadingProjectName,
    hostBadgeLabel: hostBadge?.label ?? null,
    pullRequestLabel: prHint
      ? t("workspace.git.pr.accessibility.pullRequest", {
          number: prHint.number,
          context: getForgePresentation(normalizeForge(prHint.forge)).changeRequestContext,
        })
      : null,
    serviceLabel: serviceSummary
      ? t(workspaceServiceLabelKey(serviceSummary), { name: serviceSummary.name })
      : null,
  });
}

/** The row's title line and the meta line under it. */
function WorkspaceRowText({
  workspace,
  hostBadge,
  leadingProjectName,
  leadingProjectNameCue,
  isCreating,
  showShortcut,
}: {
  workspace: SidebarWorkspaceEntry;
  hostBadge: HostBadgeModel | null;
  leadingProjectName: string | null;
  leadingProjectNameCue: string | null;
  isCreating: boolean;
  showShortcut: boolean;
}) {
  const { t } = useTranslation();
  const {
    settings: { sidebarWorkspaceTrailing },
  } = useAppSettings();
  const labels = useWorkspaceLabelDefinitions(workspace.serverId, workspace.labels);
  const title = resolveSidebarWorkspacePrimaryLabel({ workspace });
  const hasTrailing =
    (sidebarWorkspaceTrailing === "diff" && workspace.diffStat !== null) ||
    (sidebarWorkspaceTrailing === "timestamp" && workspace.statusEnteredAt !== null);
  return (
    // The meta line sits right under the title, as in the Expo app (no gap between the two).
    <span className="flex min-w-0 flex-1 flex-wrap items-start gap-x-2">
      <span
        className={cn(
          "min-h-5 min-w-0 flex-1 truncate leading-5",
          isCreating && "text-muted-foreground",
        )}
      >
        {title}
      </span>
      {isCreating ? (
        <span className="shrink-0 self-center text-xs text-muted-foreground">
          {t("sidebar.workspace.status.creating")}
        </span>
      ) : null}
      {hasTrailing && !showShortcut ? (
        <span className="shrink-0 self-center">
          <WorkspaceTrailingContent workspace={workspace} trailing={sidebarWorkspaceTrailing} />
        </span>
      ) : null}
      <span className="w-full min-w-0 max-w-full basis-full">
        <WorkspaceMetaRow
          currentBranch={workspace.currentBranch}
          projectName={leadingProjectName ?? workspace.projectName}
          projectNameCue={leadingProjectNameCue}
          hostBadge={hostBadge}
          prHint={workspace.prHint}
          serviceSummary={selectWorkspaceServiceSummary(workspace.scripts)}
          labels={labels}
        />
      </span>
    </span>
  );
}

function WorkspaceRowLeading({
  workspace,
  leadingProjectName,
  leadingProjectIconDataUri,
  loading,
  reserveIdleSpace,
  isSelectionMode,
  isBulkSelected,
}: {
  workspace: SidebarWorkspaceEntry;
  leadingProjectName: string | null;
  leadingProjectIconDataUri: string | null;
  loading: boolean;
  reserveIdleSpace: boolean;
  isSelectionMode: boolean;
  isBulkSelected: boolean;
}) {
  if (isSelectionMode && !isHomeWorkspace(workspace)) {
    return (
      <span className="flex h-5 shrink-0 items-center">
        <Checkbox
          checked={isBulkSelected}
          tabIndex={-1}
          className="pointer-events-none size-4"
          data-testid={`sidebar-workspace-checkbox-${workspace.workspaceKey}`}
        />
      </span>
    );
  }
  return (
    <span className="flex h-5 shrink-0 items-center">
      {leadingProjectName ? (
        <ProjectStatusIndicator
          iconDataUri={leadingProjectIconDataUri}
          displayName={leadingProjectName}
          projectViewKey={workspace.projectViewKey}
          statusBucket={workspace.statusBucket}
          loading={loading}
          testId={`sidebar-row-project-icon-${workspace.workspaceKey}`}
        />
      ) : (
        <WorkspaceStatusIndicator
          bucket={workspace.statusBucket}
          workspaceKind={workspace.workspaceKind}
          loading={loading}
          reserveIdleSpace={reserveIdleSpace}
        />
      )}
    </span>
  );
}

function WorkspaceRowKebab({
  workspaceKey,
  actions,
  open,
  onOpenChange,
}: {
  workspaceKey: string;
  actions: WorkspaceMenuActions;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation();
  const isCompact = useIsCompactFormFactor();
  return (
    <DropdownMenu open={open} onOpenChange={onOpenChange}>
      <DropdownMenuTrigger asChild>
        <SidebarMenuAction
          showOnHover={!isCompact}
          className={isCompact ? "size-7! top-1/2! -translate-y-1/2" : undefined}
          aria-label={t("sidebar.workspace.actions.menu")}
          data-testid={`sidebar-workspace-kebab-${workspaceKey}`}
          // Hover-revealed on desktop: not a Tab stop (docs/hover.md).
          tabIndex={isCompact ? undefined : -1}
        >
          <EllipsisVertical />
        </SidebarMenuAction>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-[260px]">
        <WorkspaceMenuItems kit={dropdownMenuKit} actions={actions} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

type WorkspaceRowLinkProps = ComponentProps<"a"> &
  Pick<
    WorkspaceRowProps,
    | "workspace"
    | "hostBadge"
    | "leadingProjectName"
    | "leadingProjectNameCue"
    | "leadingProjectIconDataUri"
    | "selected"
    | "reserveIdleStatusIndicatorSpace"
    | "isCreating"
    | "onWorkspacePress"
    | "sortable"
  > & { isArchiving: boolean; showShortcut: boolean };

/**
 * The row itself, a link to the workspace inside shadcn's SidebarMenuButton. The menu button and
 * Radix's hover-card and context-menu triggers merge their props and ref into it, so it spreads
 * the rest onto the anchor.
 */
function WorkspaceRowLink({
  workspace,
  hostBadge = null,
  leadingProjectName = null,
  leadingProjectNameCue = null,
  leadingProjectIconDataUri = null,
  selected,
  reserveIdleStatusIndicatorSpace = true,
  isCreating = false,
  onWorkspacePress,
  sortable,
  isArchiving,
  showShortcut,
  onClick,
  className,
  ref,
  ...rest
}: WorkspaceRowLinkProps) {
  // The triggers' ref (hover-card anchoring) and the drag handle's ref both need the anchor.
  const dragHandleRef = sortable?.handle.ref;
  const setRefs = useCallback(
    (node: HTMLAnchorElement | null) => {
      dragHandleRef?.(node);
      if (typeof ref === "function") ref(node);
      else if (ref) ref.current = node;
    },
    [dragHandleRef, ref],
  );
  const connectionStatus = useHostRuntimeConnectionStatus(workspace.serverId);
  const isHostDisconnected = connectionStatus === "offline" || connectionStatus === "error";
  const accessibilityLabel = useRowAccessibilityLabel(workspace, leadingProjectName, hostBadge);
  const isSelectionMode = useIsSidebarSelectionMode();
  const isBulkSelected = useIsWorkspaceBulkSelected(workspace.workspaceKey);
  const isFixedActionRow = isHomeWorkspace(workspace);
  const navigate = useCallback(() => {
    if (isArchiving) return;
    onWorkspacePress?.();
    navigateToWorkspace({ serverId: workspace.serverId, workspaceId: workspace.workspaceId });
  }, [isArchiving, onWorkspacePress, workspace.serverId, workspace.workspaceId]);
  const selectionPress = useWorkspaceSelectionPress({
    workspaceKey: workspace.workspaceKey,
    onNavigate: navigate,
  });
  const handleClick = useCallback(
    (event: MouseEvent<HTMLAnchorElement>) => {
      onClick?.(event);
      if (isFixedActionRow) {
        if (!isPlainLeftClick(event)) return;
        event.preventDefault();
        navigate();
        return;
      }
      if (event.button !== 0 || event.altKey) return;
      event.preventDefault();
      selectionPress.onPress(event);
    },
    [isFixedActionRow, navigate, onClick, selectionPress],
  );
  return (
    <a
      {...withDragListeners(rest, sortable?.handle.listeners)}
      ref={setRefs}
      href={buildHostWorkspaceRoute(workspace.serverId, workspace.workspaceId)}
      onClick={handleClick}
      aria-label={accessibilityLabel}
      aria-current={selected ? "page" : undefined}
      aria-disabled={isArchiving || undefined}
      // What the e2e helpers read for selection (the Expo app's row carried aria-selected, which a
      // link does not take; aria-current is the link's).
      data-selected={selected ? "true" : "false"}
      data-sidebar-workspace-key={isFixedActionRow ? undefined : workspace.workspaceKey}
      data-testid={`sidebar-workspace-row-${workspace.workspaceKey}`}
      className={cn(className, isHostDisconnected && "opacity-60")}
    >
      <WorkspaceRowLeading
        workspace={workspace}
        leadingProjectName={leadingProjectName}
        leadingProjectIconDataUri={leadingProjectIconDataUri}
        loading={isArchiving || isCreating}
        reserveIdleSpace={reserveIdleStatusIndicatorSpace}
        isSelectionMode={isSelectionMode}
        isBulkSelected={isBulkSelected}
      />
      <WorkspaceRowText
        workspace={workspace}
        hostBadge={hostBadge}
        leadingProjectName={leadingProjectName}
        leadingProjectNameCue={leadingProjectNameCue}
        isCreating={isCreating}
        showShortcut={showShortcut}
      />
    </a>
  );
}

/** One workspace in the sidebar: status, title, meta line, trailing info, its menus and its dialogs. */
export const WorkspaceRow = memo(function WorkspaceRow(props: WorkspaceRowProps) {
  const { workspace, selected, sortable } = props;
  const [renameOpen, setRenameOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [contextMenuOpen, setContextMenuOpen] = useState(false);
  const openRename = useCallback(() => setRenameOpen(true), []);
  const closeRename = useCallback(() => setRenameOpen(false), []);
  const actions = useWorkspaceMenuActions({
    workspace,
    selected,
    canCopyBranchName: props.canCopyBranchName,
    canPin: props.canPin,
    onToggleWorkspacePin: props.onToggleWorkspacePin,
    openRename,
    archiveRiskMenuOpen: menuOpen || contextMenuOpen,
  });
  const isDragging = sortable?.isDragging === true;
  const anyMenuOpen = menuOpen || contextMenuOpen;
  // shadcn's two-line menu button is its lg size; a row without a meta line is the default one.
  const labels = useWorkspaceLabelDefinitions(workspace.serverId, workspace.labels);
  const metaItems = useWorkspaceMetaRowItems({
    currentBranch: workspace.currentBranch,
    projectName: props.leadingProjectName ?? workspace.projectName,
    projectNameCue: props.leadingProjectNameCue ?? null,
    hostBadge: props.hostBadge ?? null,
    prHint: workspace.prHint,
    serviceSummary: selectWorkspaceServiceSummary(workspace.scripts),
    labels,
  });
  const isSelectionMode = useIsSidebarSelectionMode();
  const isBulkSelected = useIsWorkspaceBulkSelected(workspace.workspaceKey);
  const showShortcut = props.showShortcutBadge && props.shortcutNumber !== null;
  // As in the Expo app, only rows that can be archived carry the kebab; the right-click menu is always there.
  const hasKebab = !isSelectionMode && !actions.isArchiving && actions.onArchive !== undefined;

  return (
    <SidebarMenuItem
      ref={sortable?.nodeRef}
      style={sortable?.style}
      className={cn(isDragging && "rounded-md bg-sidebar shadow-md")}
    >
      <ContextMenu onOpenChange={setContextMenuOpen}>
        <WorkspaceHoverCard workspace={workspace} disabled={anyMenuOpen || isDragging}>
          <ContextMenuTrigger asChild>
            <SidebarMenuButton
              asChild
              isActive={isSelectionMode && !isHomeWorkspace(workspace) ? isBulkSelected : selected}
              size={metaItems.length > 0 ? "lg" : "default"}
            >
              <WorkspaceRowLink
                workspace={workspace}
                hostBadge={props.hostBadge}
                leadingProjectName={props.leadingProjectName}
                leadingProjectNameCue={props.leadingProjectNameCue}
                leadingProjectIconDataUri={props.leadingProjectIconDataUri}
                selected={selected}
                reserveIdleStatusIndicatorSpace={props.reserveIdleStatusIndicatorSpace}
                isCreating={props.isCreating}
                onWorkspacePress={props.onWorkspacePress}
                sortable={sortable}
                isArchiving={actions.isArchiving}
                showShortcut={showShortcut}
              />
            </SidebarMenuButton>
          </ContextMenuTrigger>
        </WorkspaceHoverCard>
        <ContextMenuContent
          className="w-[260px]"
          data-testid={`sidebar-workspace-context-menu-${workspace.workspaceKey}`}
        >
          <WorkspaceMenuItems kit={contextMenuKit} actions={actions} />
        </ContextMenuContent>
      </ContextMenu>
      {showShortcut ? (
        <SidebarMenuBadge>
          <Kbd>{props.shortcutNumber}</Kbd>
        </SidebarMenuBadge>
      ) : null}
      {hasKebab && !showShortcut ? (
        <WorkspaceRowKebab
          workspaceKey={workspace.workspaceKey}
          actions={actions}
          open={menuOpen}
          onOpenChange={setMenuOpen}
        />
      ) : null}
      <WorkspaceRenameModal
        visible={renameOpen}
        workspace={workspace}
        onClose={closeRename}
        testID={`sidebar-workspace-rename-modal-${workspace.workspaceKey}`}
      />
    </SidebarMenuItem>
  );
});
