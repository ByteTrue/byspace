import type { CSSProperties } from "react";
import { CircleAlert, Folder, FolderGit2, Monitor } from "lucide-react";
import { STATUS_BUCKET_LABELS } from "@/sidebar/status-view-model";
import type { SidebarWorkspaceEntry } from "@/sidebar/use-sidebar-workspaces-list";
import { NO_PROJECT_VIEW_KEY } from "@/projects/workspace-structure";
import { ProjectIconView } from "@/projects/project-icon-view";
import { projectIconPlaceholderLabelFromDisplayName } from "@/utils/project-display-name";
import { getProjectStatusBadgeContent } from "@/sidebar/project-status-badge-content";
import type { SidebarStateBucket } from "@/sidebar/agent-state";
import { shouldRenderSyncedStatusLoader } from "@/sidebar/status-loader";
import { StatusRingGlyph } from "@/widgets/status-ring";
import { cn } from "cn";
import { Spinner } from "@/ui/spinner";

const DOT_CLASS: Record<SidebarStateBucket, string | null> = {
  needs_input: "bg-status-dot-warning",
  failed: "bg-status-dot-danger",
  running: "bg-status-dot-running",
  attention: "bg-status-dot-success",
  done: null,
};

/** The Expo app's WorkspaceStatusIndicator: what a workspace row shows in its leading slot. */
export function WorkspaceStatusIndicator({
  bucket,
  workspaceKind,
  loading = false,
  reserveIdleSpace = true,
}: {
  bucket: SidebarWorkspaceEntry["statusBucket"];
  workspaceKind: SidebarWorkspaceEntry["workspaceKind"];
  loading?: boolean;
  reserveIdleSpace?: boolean;
}) {
  const slot = "flex size-4 shrink-0 items-center justify-center";
  if (loading) {
    return (
      <span className={slot} data-testid="workspace-status-indicator-loading">
        <StatusRingGlyph />
      </span>
    );
  }
  if (shouldRenderSyncedStatusLoader({ bucket })) {
    return (
      <span className={slot} data-testid="workspace-status-indicator-running">
        <StatusRingGlyph />
      </span>
    );
  }
  if (bucket === "needs_input") {
    return (
      <span className={slot} data-testid="workspace-status-indicator-needs_input">
        <CircleAlert className="size-3 fill-status-dot-warning text-background" />
      </span>
    );
  }
  if (bucket === "attention") {
    return (
      <span className={slot} data-testid="workspace-status-indicator-attention">
        <span className="size-1.5 rounded-full bg-status-dot-success" />
      </span>
    );
  }
  if (bucket === "done") {
    return reserveIdleSpace ? (
      <span className={slot} data-testid="workspace-status-indicator-done">
        <span className="size-1.5 rounded-full bg-muted-foreground opacity-30" />
      </span>
    ) : null;
  }
  let KindIcon = Folder;
  if (workspaceKind === "local_checkout") KindIcon = Monitor;
  else if (workspaceKind === "worktree") KindIcon = FolderGit2;
  const dot = DOT_CLASS[bucket];
  return (
    <span className={cn(slot, "relative")} data-testid={`workspace-status-indicator-${bucket}`}>
      <KindIcon className="size-3.5 text-muted-foreground" />
      {dot ? (
        <span
          className={cn(
            // The Expo app's statusDotOverlay: an 8px dot with a 1px border in the page colour at
            // the bottom-right of a 16x20 slot, i.e. 2px below this 16px one.
            "absolute right-0 -bottom-0.5 size-2 rounded-full border border-background",
            dot,
          )}
        />
      ) : null}
    </span>
  );
}

// The Expo app's callers size the initial themselves: 9px in the project row, 8px in the
// display-preferences project filter.
const PROJECT_INITIAL_STYLE: Record<number, CSSProperties> = {
  16: { fontSize: 9 },
  14: { fontSize: 8 },
};

/** A project's icon, or its initial on the project's identity colour (the Expo app's ProjectIconView). */
export function ProjectIcon({
  iconDataUri,
  displayName,
  projectViewKey,
  size = 16,
}: {
  iconDataUri: string | null;
  displayName: string;
  projectViewKey: string;
  size?: number;
}) {
  if (projectViewKey === NO_PROJECT_VIEW_KEY)
    return <Folder size={size} className="text-muted-foreground" />;
  return (
    <ProjectIconView
      iconDataUri={iconDataUri}
      initial={projectIconPlaceholderLabelFromDisplayName(displayName).charAt(0).toUpperCase()}
      projectViewKey={projectViewKey}
      size={size}
      textStyle={PROJECT_INITIAL_STYLE[size]}
    />
  );
}

function ProjectStatusBadgeGlyph({
  badge,
}: {
  badge: NonNullable<ReturnType<typeof getProjectStatusBadgeContent>>;
}) {
  if (badge.kind === "alert")
    return <CircleAlert className="size-3 fill-status-dot-warning text-background" />;
  if (badge.bucket === "running") return <StatusRingGlyph className="size-2.5" />;
  return (
    <span
      data-testid="project-status-dot"
      className={cn("size-1.5 rounded-full", DOT_CLASS[badge.bucket])}
    />
  );
}

/** The project icon with the workspace's status as a badge on its corner. */
export function ProjectStatusIndicator({
  iconDataUri,
  displayName,
  projectViewKey,
  statusBucket,
  loading = false,
  testId,
}: {
  iconDataUri: string | null;
  displayName: string;
  projectViewKey: string;
  statusBucket: SidebarStateBucket | null;
  loading?: boolean;
  testId?: string;
}) {
  const badgeBucket = loading ? "running" : statusBucket;
  const badge = getProjectStatusBadgeContent(badgeBucket);
  return (
    <span
      className="relative flex size-4 shrink-0 items-center justify-center"
      data-testid={
        testId ??
        (statusBucket && statusBucket !== "done"
          ? `project-status-indicator-${statusBucket}`
          : "project-icon-only")
      }
    >
      <ProjectIcon
        iconDataUri={iconDataUri}
        displayName={displayName}
        projectViewKey={projectViewKey}
      />
      {badge && badgeBucket ? (
        <span
          role="status"
          aria-label={STATUS_BUCKET_LABELS[badgeBucket]}
          data-testid="project-status-badge"
          className="absolute -right-1 -bottom-1 flex size-3 items-center justify-center rounded-full bg-sidebar"
        >
          <ProjectStatusBadgeGlyph badge={badge} />
        </span>
      ) : null}
    </span>
  );
}

/** The project row's leading slot: the icon, or a spinner while the project is being removed. */
export function ProjectLeadingVisual({
  displayName,
  iconDataUri,
  projectViewKey,
  isArchiving = false,
}: {
  displayName: string;
  iconDataUri: string | null;
  projectViewKey: string;
  isArchiving?: boolean;
}) {
  if (isArchiving) {
    return (
      <span
        className="flex size-4 shrink-0 items-center justify-center"
        data-testid="project-status-indicator-archiving"
      >
        <Spinner className="size-3 text-muted-foreground" />
      </span>
    );
  }
  return (
    <ProjectStatusIndicator
      iconDataUri={iconDataUri}
      displayName={displayName}
      projectViewKey={projectViewKey}
      statusBucket={null}
    />
  );
}
