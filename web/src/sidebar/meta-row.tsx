import { Badge } from "@/ui/badge";
import { useCallback, useMemo, type MouseEvent, type ReactNode } from "react";
import {
  ExternalLink,
  Folder,
  GitBranch,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  Globe,
} from "lucide-react";
import { HostIconGlyph } from "@/hosts/host-icon-glyph";
import { useTranslation } from "react-i18next";
import { workspaceLabelKey, type WorkspaceLabelDefinition } from "@/protocol/workspace-labels";
import { useSidebarMetaPreferences } from "@/sidebar/display-preferences/model";
import { toFilledQuarters, type CheckSummary } from "@/sidebar/workspace-meta-row/check-summary";
import { selectMetaRowItems, type MetaRowItem } from "@/sidebar/workspace-meta-row/meta-items";
import {
  workspaceServiceLabelKey,
  type WorkspaceServiceSummary,
} from "@/sidebar/workspace-meta-row/service-summary";
import { getForgePresentation, normalizeForge } from "@/git/forge";
import { DiffStat } from "@/git/diff-stat";
import type { PrHint } from "@/git/pr-hint";
import type { HostBadgeModel } from "@/hosts/appearance";
import { useCompactTimeAgo } from "@/hooks/use-compact-time-ago";
import type { SidebarWorkspaceEntry } from "@/sidebar/use-sidebar-workspaces-list";
import type { SidebarWorkspaceTrailing } from "@/hooks/use-settings";
import { identityForeground, identityTint } from "@/styles/identity-colors";
import { openExternalUrl } from "@/platform/open-external-url";
import { cn } from "cn";
import { useResolvedColorScheme } from "@/app/color-scheme";

const PR_STATE_ICON = {
  open: GitPullRequest,
  merged: GitMerge,
  closed: GitPullRequestClosed,
} as const;
const PR_STATE_CLASS = {
  open: "text-status-success",
  merged: "text-status-merged",
  closed: "text-status-danger",
} as const;
const PR_STATE_LABEL_KEYS = {
  merged: "workspace.git.pr.states.merged",
  closed: "workspace.git.pr.states.closed",
} as const;
const CHECK_STATE_LABEL_KEYS = {
  passed: "workspace.git.pr.checksSummary.passedLabel",
  failed: "workspace.git.pr.checksSummary.failedLabel",
  running: "workspace.git.pr.checksSummary.runningLabel",
} as const;
const CHECK_STATE_ACCESSIBLE_KEYS = {
  passed: "workspace.git.pr.checksSummary.passedAccessible",
  failed: "workspace.git.pr.checksSummary.failedAccessible",
  running: "workspace.git.pr.checksSummary.runningAccessible",
} as const;
const CHECK_STATE_CLASS = {
  passed: "text-status-success",
  failed: "text-status-danger",
  running: "text-status-warning",
} as const;

export function PullRequestStateIcon({
  state,
  className,
}: {
  state: PrHint["state"];
  className?: string;
}) {
  const Icon = PR_STATE_ICON[state];
  return <Icon className={cn("size-3 shrink-0", PR_STATE_CLASS[state], className)} />;
}

/** The Expo app's CheckIndicator: a ring with a tick, a cross, or a pie of finished checks. */
export function CheckIndicator({
  summary,
  className,
}: {
  summary: CheckSummary;
  className?: string;
}) {
  const fraction = summary.state === "running" ? toFilledQuarters(summary) : 0;
  let pie: ReactNode = null;
  if (summary.state === "running" && fraction > 0) {
    if (fraction >= 1) {
      pie = <circle cx="12" cy="12" r="7" fill="currentColor" />;
    } else {
      const angle = fraction * 2 * Math.PI;
      const endX = 12 + 7 * Math.sin(angle);
      const endY = 12 - 7 * Math.cos(angle);
      pie = (
        <path
          d={`M 12 12 L 12 5 A 7 7 0 ${fraction > 0.5 ? 1 : 0} 1 ${endX} ${endY} Z`}
          fill="currentColor"
        />
      );
    }
  }
  return (
    <svg
      viewBox="0 0 24 24"
      className={cn("size-3 shrink-0", CHECK_STATE_CLASS[summary.state], className)}
      aria-hidden="true"
    >
      <circle cx="12" cy="12" r="11" stroke="currentColor" strokeWidth="2" fill="none" />
      {summary.state === "running" ? (
        pie
      ) : (
        <path
          d={
            summary.state === "passed"
              ? "M8 12.5 L11 15.5 L16.5 9"
              : "M8.5 8.5 L15.5 15.5 M15.5 8.5 L8.5 15.5"
          }
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          fill="none"
        />
      )}
    </svg>
  );
}

export function HostBadge({ badge }: { badge: HostBadgeModel }) {
  const scheme = useResolvedColorScheme();
  const color = badge.color === "none" ? undefined : identityForeground(badge.color, scheme);
  const colorStyle = useMemo(() => (color ? { color } : undefined), [color]);
  return (
    <span
      className="flex min-w-0 shrink items-center gap-[3px]"
      data-testid={`host-badge-${badge.serverId}`}
      aria-label={badge.label}
    >
      <HostIconGlyph icon={badge.icon} color={badge.color} size={12} className="shrink-0" />
      {badge.showLabel ? (
        <span className="truncate" style={colorStyle}>
          {badge.label}
        </span>
      ) : null}
    </span>
  );
}

export function WorkspaceLabelChip({ label }: { label: WorkspaceLabelDefinition }) {
  const scheme = useResolvedColorScheme();
  const style = useMemo(
    () => ({
      backgroundColor: identityTint(label.color),
      color: identityForeground(label.color, scheme),
    }),
    [label.color, scheme],
  );
  return (
    <span
      className="min-w-0 shrink truncate rounded-sm px-1"
      style={style}
      data-testid={`workspace-label-chip-${label.name}`}
    >
      {label.name}
    </span>
  );
}

function stopRowPress(event: MouseEvent) {
  event.stopPropagation();
  event.preventDefault();
}

function PullRequestItem({ hint }: { hint: PrHint }) {
  const { t } = useTranslation();
  const presentation = getForgePresentation(normalizeForge(hint.forge));
  const open = useCallback(
    (event: MouseEvent) => {
      stopRowPress(event);
      void openExternalUrl(hint.url);
    },
    [hint.url],
  );
  return (
    <Badge asChild variant="outline" className="group/pr shrink-0">
      <button
        type="button"
        aria-label={t("workspace.git.pr.accessibility.pullRequest", {
          number: hint.number,
          context: presentation.changeRequestContext,
        })}
        onClick={open}
        onPointerDown={stopRowPress}
      >
        <PullRequestStateIcon state={hint.state} className="group-hover/pr:hidden" />
        <ExternalLink className="hidden group-hover/pr:block" />
        {hint.number}
        {hint.state === "open" ? "" : ` ${t(PR_STATE_LABEL_KEYS[hint.state])}`}
      </button>
    </Badge>
  );
}

function ChecksItem({ summary, label }: { summary: CheckSummary; label: boolean }) {
  const { t } = useTranslation();
  return (
    <span
      className="flex shrink-0 items-center gap-[3px]"
      aria-label={t(CHECK_STATE_ACCESSIBLE_KEYS[summary.state])}
      data-testid={`sidebar-workspace-checks-${summary.state}`}
    >
      <CheckIndicator summary={summary} />
      {label ? (
        <span className={CHECK_STATE_CLASS[summary.state]}>
          {t(CHECK_STATE_LABEL_KEYS[summary.state])}
        </span>
      ) : null}
    </span>
  );
}

function ServiceItem({ summary }: { summary: WorkspaceServiceSummary }) {
  const { t } = useTranslation();
  const unhealthy = summary.health === "unhealthy";
  return (
    <span
      className="flex min-w-0 shrink items-center gap-[3px]"
      aria-label={t(workspaceServiceLabelKey(summary), { name: summary.name })}
      data-testid={unhealthy ? "workspace-service-unhealthy" : "workspace-service"}
    >
      <Globe
        className={cn("size-3 shrink-0", unhealthy ? "text-status-danger" : "text-status-success")}
      />
      <span className={cn("truncate", unhealthy && "text-status-danger")}>{summary.name}</span>
    </span>
  );
}

function MetaItem({
  item,
  hostBadge,
}: {
  item: MetaRowItem;
  hostBadge: HostBadgeModel | null;
}): ReactNode {
  switch (item.kind) {
    case "branch":
      return (
        <span className="flex min-w-0 items-center gap-[3px]">
          <GitBranch className="size-3 shrink-0" />
          <span className="truncate">{item.name}</span>
        </span>
      );
    case "project": {
      return (
        <span
          className="flex min-w-0 shrink items-center gap-[3px]"
          data-testid="sidebar-workspace-project"
        >
          <Folder className="size-3 shrink-0" />
          <span className="truncate">{item.name}</span>
          {item.cue ? (
            <>
              <span aria-hidden="true" className="text-muted-foreground">
                ·
              </span>
              <span
                className="truncate text-muted-foreground"
                data-testid="sidebar-workspace-project-cue"
              >
                {item.cue}
              </span>
            </>
          ) : null}
        </span>
      );
    }
    case "host":
      return hostBadge ? <HostBadge badge={hostBadge} /> : null;
    case "changeRequest":
      return <PullRequestItem hint={item.hint} />;
    case "checks":
      return <ChecksItem summary={item.summary} label={item.label} />;
    case "labels":
      return (
        <span className="flex min-w-0 shrink items-center gap-1">
          {item.labels.map((label) => (
            <WorkspaceLabelChip key={workspaceLabelKey(label.name)} label={label} />
          ))}
        </span>
      );
    case "services":
      return <ServiceItem summary={item.summary} />;
  }
}

const EMPTY_LABELS: readonly WorkspaceLabelDefinition[] = [];

/** The line under a workspace name: project, host, change request, checks, labels, service. */
interface WorkspaceMetaRowInput {
  currentBranch?: string | null;
  projectName: string | null;
  projectNameCue?: string | null;
  hostBadge: HostBadgeModel | null;
  prHint: PrHint | null;
  serviceSummary: WorkspaceServiceSummary | null;
  labels?: readonly WorkspaceLabelDefinition[];
}

/** What the meta row shows; empty when the display preferences leave nothing to show. */
export function useWorkspaceMetaRowItems({
  currentBranch,
  projectName,
  projectNameCue = null,
  hostBadge,
  prHint,
  serviceSummary,
  labels = EMPTY_LABELS,
}: WorkspaceMetaRowInput) {
  const { rowItems, checksDisplay } = useSidebarMetaPreferences();
  return selectMetaRowItems({
    currentBranch,
    projectName,
    projectNameCue,
    hasHostBadge: hostBadge !== null,
    prHint,
    serviceSummary,
    labels,
    visible: rowItems,
    checksDisplay,
  });
}

export function WorkspaceMetaRow(props: WorkspaceMetaRowInput) {
  const items = useWorkspaceMetaRowItems(props);
  const { hostBadge } = props;
  if (items.length === 0) return null;
  return (
    // The Expo app's meta row: 6px between items and the dots, 3px inside an item.
    <span className="flex w-full min-w-0 max-w-full overflow-hidden items-center gap-x-1.5 gap-y-1 text-xs text-muted-foreground">
      {items.map((item, index) => (
        <span key={item.kind} className="inline-flex min-w-0 max-w-full items-center gap-1.5">
          {index > 0 ? (
            <span aria-hidden="true" className="shrink-0 text-muted-foreground">
              ·
            </span>
          ) : null}
          <MetaItem item={item} hostBadge={hostBadge} />
        </span>
      ))}
    </span>
  );
}

// The Expo app's DiffStat, which the sidebar and the hover card share with the Changes pane.
export { DiffStat };

function WorkspaceTimestamp({ enteredAt }: { enteredAt: Date }) {
  const label = useCompactTimeAgo(enteredAt);
  return (
    <span
      className="h-5 shrink-0 text-xs leading-5 text-muted-foreground"
      data-testid="sidebar-workspace-timestamp"
    >
      {label}
    </span>
  );
}

/** What a workspace row shows on its right edge: the diff, or how long it has been in its state. */
export function WorkspaceTrailingContent({
  workspace,
  trailing,
}: {
  workspace: SidebarWorkspaceEntry;
  trailing: SidebarWorkspaceTrailing;
}) {
  if (trailing === "diff" && workspace.diffStat) {
    return (
      <DiffStat additions={workspace.diffStat.additions} deletions={workspace.diffStat.deletions} />
    );
  }
  if (trailing === "timestamp" && workspace.statusEnteredAt) {
    return <WorkspaceTimestamp enteredAt={workspace.statusEnteredAt} />;
  }
  return null;
}
