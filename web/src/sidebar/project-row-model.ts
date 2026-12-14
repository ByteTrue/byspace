import { shallow } from "zustand/shallow";
import type { HostRuntimeConnectionStatus } from "@/runtime/host-runtime";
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
  // The new-workspace screen honors an explicit route host, even when it is offline.
  for (const preferredServerId of preferredServerIds) {
    const host = eligibleHosts.find((candidate) => candidate.serverId === preferredServerId);
    const target = host ? hostTarget(host) : null;
    if (target) return target;
  }
  // With no eligible online placement, keep the cached target for an offline draft.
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

// The directory retains disconnected Hosts. Try online placements in pin, local,
// then Project order before falling back to that cached directory.
export function buildPreferredServerIdsByProjectViewKey(input: {
  projects: ReadonlyArray<Pick<SidebarProjectEntry, "viewKey" | "hosts">>;
  defaultHostByProject: Record<string, string | undefined>;
  hostConnectionStatusByServerId: ReadonlyMap<string, HostRuntimeConnectionStatus>;
  localServerId: string | null;
  previous?: ReadonlyMap<string, string[]>;
}): Map<string, string[]> {
  const map = new Map<string, string[]>();
  for (const project of input.projects) {
    if (project.hosts.length < 2) continue;
    const pinnedServerId = input.defaultHostByProject[project.viewKey];
    const preferred: string[] = [];
    let local: string | undefined;
    let pinned: string | undefined;
    for (const { serverId } of project.hosts) {
      if (input.hostConnectionStatusByServerId.get(serverId) !== "online") continue;
      if (serverId === pinnedServerId) pinned = serverId;
      else if (serverId === input.localServerId) local = serverId;
      else preferred.push(serverId);
    }
    if (local) preferred.unshift(local);
    if (pinned) preferred.unshift(pinned);
    if (!preferred.length) continue;
    // One Host reconnecting must not invalidate other Projects' memoized row models.
    const previous = input.previous?.get(project.viewKey);
    const unchanged = previous && shallow(previous, preferred);
    map.set(project.viewKey, unchanged ? previous : preferred);
  }
  return map;
}

// Keep the list context stable when a status change does not affect any Project.
export function isSamePreferredServerIds(
  prev: ReadonlyMap<string, readonly string[]>,
  next: ReadonlyMap<string, readonly string[]>,
): boolean {
  if (prev.size !== next.size) return false;
  for (const [viewKey, ids] of next) {
    if (!shallow(prev.get(viewKey), ids)) return false;
  }
  return true;
}

export function buildSidebarProjectRowModel(input: {
  project: SidebarProjectEntry;
  /** Online candidates from buildPreferredServerIdsByProjectViewKey. */
  preferredServerIds?: readonly string[];
}): SidebarProjectRowModel {
  return {
    kind: "project_section",
    trailingAction: projectTrailingAction(input.project, input.preferredServerIds ?? []),
  };
}
