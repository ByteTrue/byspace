import { buildNewWorkspaceRoute } from "@/utils/host-routes";
import { isHomeProjectViewKey } from "@/chief/home-workspace";
import { canHostPlacementAcceptNewWorkspace } from "@/projects/host-project-model";
import type {
  SidebarProjectEntry,
  SidebarWorkspaceEntry,
} from "@/sidebar/use-sidebar-workspaces-list";
import { createProjectIconTarget, type ProjectIconTarget } from "@/projects/icon-target";

export interface SidebarProjectHostTarget {
  serverId: string;
  projectId: string;
  iconWorkingDir: string;
  customIconRevision?: string | null;
  iconRevision?: string;
}

export type SidebarProjectTrailingAction =
  | { kind: "new_workspace"; target: SidebarProjectHostTarget }
  | { kind: "none" };

export interface SidebarProjectSectionRowModel {
  kind: "project_section";
  trailingAction: SidebarProjectTrailingAction;
}

export type SidebarProjectRowModel = SidebarProjectSectionRowModel;

function hostTarget(input: {
  serverId: string;
  projectId: string;
  iconWorkingDir: string;
  customIconRevision?: string | null;
  iconRevision?: string;
}): SidebarProjectHostTarget | null {
  const iconWorkingDir = input.iconWorkingDir.trim();
  if (!input.serverId || !iconWorkingDir) {
    return null;
  }
  return {
    serverId: input.serverId,
    projectId: input.projectId,
    iconWorkingDir,
    customIconRevision: input.customIconRevision,
    iconRevision: input.iconRevision,
  };
}

export function buildProjectWorkspaceRoute(target: SidebarProjectHostTarget, displayName: string) {
  return buildNewWorkspaceRoute({
    serverId: target.serverId,
    projectId: target.projectId,
    sourceDirectory: target.iconWorkingDir,
    displayName,
  });
}

interface RecentProjectCandidate extends SidebarProjectHostTarget {
  displayName: string;
  hostLabel: string;
  activity: number;
}

export interface RecentProjectTarget extends RecentProjectCandidate {
  pathLabel: string | null;
}

export function recentProjectTargets(input: {
  projects: readonly SidebarProjectEntry[];
  workspaceEntriesByKey: ReadonlyMap<string, SidebarWorkspaceEntry>;
  onlineHosts: ReadonlyMap<string, string>;
}): RecentProjectTarget[] {
  const targets: RecentProjectCandidate[] = [];
  for (const project of input.projects) {
    if (isHomeProjectViewKey(project.viewKey)) continue;
    // One placement per Host in a sidebar Project, even when it has several branches.
    const activityByHost = new Map<string, number>();
    for (const { serverId, workspaceKey } of project.workspaces) {
      const entry = input.workspaceEntriesByKey.get(workspaceKey);
      if (!entry || entry.archivingAt) continue;
      const activity = entry.statusEnteredAt?.getTime() ?? 0;
      activityByHost.set(serverId, Math.max(activityByHost.get(serverId) ?? 0, activity));
    }
    for (const host of project.hosts) {
      if (!canHostPlacementAcceptNewWorkspace(host) || !host.projectId) continue;
      const target = hostTarget(host);
      const hostLabel = input.onlineHosts.get(host.serverId);
      const activity = activityByHost.get(host.serverId);
      if (!target || !hostLabel || activity === undefined) continue;
      targets.push({ ...target, displayName: project.projectName, hostLabel, activity });
    }
  }
  const recent = targets.sort((a, b) => b.activity - a.activity).slice(0, 3);
  const choices: RecentProjectTarget[] = [];
  for (const target of recent) {
    const sameHostDuplicate = recent.some(
      (other) =>
        other !== target &&
        other.serverId === target.serverId &&
        other.displayName === target.displayName,
    );
    const sameHostLabel = recent.some(
      (other) =>
        other.serverId !== target.serverId &&
        other.hostLabel === target.hostLabel &&
        other.displayName === target.displayName,
    );
    // Home-relative labels can collapse different users' repositories to the same ~/repo.
    const pathLabel = sameHostDuplicate ? target.iconWorkingDir : null;
    const hostLabel = sameHostLabel ? target.hostLabel + " · " + target.serverId : target.hostLabel;
    choices.push({ ...target, hostLabel, pathLabel });
  }
  return choices;
}

export function resolveSidebarProjectIconTarget(
  project: SidebarProjectEntry,
): SidebarProjectHostTarget | null {
  for (const host of project.hosts) {
    const target = hostTarget(host);
    if (target) {
      return target;
    }
  }
  return null;
}

export type SidebarProjectIconTarget = ProjectIconTarget;

export function resolveSidebarProjectIconTargets(
  projects: readonly SidebarProjectEntry[],
): SidebarProjectIconTarget[] {
  return projects.flatMap((project) => {
    const target = resolveSidebarProjectIconTarget(project);
    const iconTarget = target
      ? createProjectIconTarget({ projectViewKey: project.viewKey, placement: target })
      : null;
    return iconTarget ? [iconTarget] : [];
  });
}

export function resolveSidebarProjectLocalPath(
  project: SidebarProjectEntry,
  localServerId: string | null,
): string {
  if (!localServerId) return "";
  return project.hosts.find((host) => host.serverId === localServerId)?.iconWorkingDir.trim() ?? "";
}

// Under 1:1 per directory, git projects can always add another worktree, while
// non-git projects can host at most one active workspace per host placement.
function resolveNewWorkspaceTarget(
  project: SidebarProjectEntry,
  preferredServerIds: readonly string[],
): SidebarProjectHostTarget | null {
  const eligibleHosts = project.hosts.filter(
    (host) =>
      host.worktreeSupport !== "unsupported" ||
      !project.workspaces.some((workspace) => workspace.serverId === host.serverId),
  );
  // The trailing action's host becomes the new-workspace route's serverId, and the
  // screen's resolver honors a known route serverId unconditionally — so the 062
  // default-host preference (project pin, then the local daemon host) has to be
  // applied here. A preferred host that does not carry the project is skipped.
  for (const preferredServerId of preferredServerIds) {
    const host = eligibleHosts.find((candidate) => candidate.serverId === preferredServerId);
    const target = host ? hostTarget(host) : null;
    if (target) return target;
  }
  for (const host of eligibleHosts) {
    const target = hostTarget(host);
    if (target) return target;
  }
  return null;
}

function projectTrailingAction(
  project: SidebarProjectEntry,
  preferredServerIds: readonly string[],
): SidebarProjectTrailingAction {
  const target = resolveNewWorkspaceTarget(project, preferredServerIds);
  return target ? { kind: "new_workspace", target } : { kind: "none" };
}

// Preferred hosts for the sidebar's "+" entry (issue 067): the project's pinned host when
// online, then the local daemon host when online and different. Offline hosts don't count,
// matching the new-workspace screen's stale-pin rule.
export function buildPreferredServerIdsByProjectViewKey(input: {
  projects: ReadonlyArray<{ viewKey: string }>;
  defaultHostByProject: Record<string, string | undefined>;
  hostConnectionStatusByServerId: ReadonlyMap<string, string>;
  localServerId: string | null;
}): Map<string, string[]> {
  const map = new Map<string, string[]>();
  for (const project of input.projects) {
    const pinnedServerId = input.defaultHostByProject[project.viewKey];
    const preferred: string[] = [];
    if (pinnedServerId && input.hostConnectionStatusByServerId.get(pinnedServerId) === "online") {
      preferred.push(pinnedServerId);
    }
    if (
      input.localServerId &&
      input.localServerId !== pinnedServerId &&
      input.hostConnectionStatusByServerId.get(input.localServerId) === "online"
    ) {
      preferred.push(input.localServerId);
    }
    if (preferred.length > 0) {
      map.set(project.viewKey, preferred);
    }
  }
  return map;
}

// Content equality for the map above. The connection-status hook returns a fresh Map on
// every host-runtime emit (agent output bumps the aggregate version), so the sidebar's
// memo must reuse the previous instance unless a preferred id actually changed —
// otherwise every unrelated emit re-renders the whole project list.
export function isSamePreferredServerIds(
  prev: ReadonlyMap<string, readonly string[]>,
  next: ReadonlyMap<string, readonly string[]>,
): boolean {
  if (prev.size !== next.size) return false;
  for (const [viewKey, ids] of next) {
    const prevIds = prev.get(viewKey);
    if (!prevIds || prevIds.length !== ids.length) return false;
    for (let index = 0; index < ids.length; index++) {
      if (prevIds[index] !== ids[index]) return false;
    }
  }
  return true;
}

export function buildSidebarProjectRowModel(input: {
  project: SidebarProjectEntry;
  /** Hosts tried before project.hosts order: the project's pinned host, then the local daemon host. Callers drop offline ones (issue 062 stale-pin rule). */
  preferredServerIds?: readonly string[];
}): SidebarProjectRowModel {
  return {
    kind: "project_section",
    trailingAction: projectTrailingAction(input.project, input.preferredServerIds ?? []),
  };
}
