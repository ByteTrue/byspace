import { isHomeProjectViewKey } from "@/chief/home-workspace";
import {
  resolveSidebarProjectIconTargets,
  type SidebarProjectIconTarget,
} from "@/sidebar/project-row-model";
import { buildSidebarShortcutSections, type SidebarShortcutModel } from "@/sidebar/shortcuts";
import { buildActiveStatusGroups, type StatusGroup } from "@/sidebar/status-view-model";
import { splitPinnedSidebarGroups, type PinnedSidebarKeys } from "@/sidebar/use-sidebar-pins";
import type {
  SidebarProjectEntry,
  SidebarWorkspaceEntry,
  SidebarWorkspacePlacement,
} from "@/sidebar/workspaces-view-model";
import { sortDoneProjectWorkspaces } from "@/sidebar/workspaces-view-model";

export interface SidebarProjectionInput {
  /** Projects visible after host, project, and label filters. */
  projects: readonly SidebarProjectEntry[];
  /** All host-filtered projects before project/label narrowing (keeps Chief anchored at top). */
  allProjects: readonly SidebarProjectEntry[];
  pinnedKeys: PinnedSidebarKeys;
  pinnedWorkspaceOrder: readonly string[];
  workspaceEntriesByKey: ReadonlyMap<string, SidebarWorkspaceEntry>;
  projectNamesByViewKey: ReadonlyMap<string, string>;
}

export interface SidebarProjection {
  chiefWorkspaces: SidebarWorkspacePlacement[];
  pinnedWorkspaces: SidebarWorkspacePlacement[];
  activeStatusGroups: StatusGroup[];
  doneProjects: SidebarProjectEntry[];
  projectIconTargets: SidebarProjectIconTarget[];
  shortcutModel: SidebarShortcutModel;
}

/**
 * Projects all sidebar data into one asymmetric flat structure:
 * 1. Chief rows fixed at top without an enclosing project header
 * 2. Pinned workspaces (never duplicated into active status buckets or Done projects)
 * 3. Active status buckets (Needs input -> Failed -> Ready to review -> Working)
 * 4. Idle (Done) Project blocks omitting empty or all-active projects
 */
export function buildSidebarProjection(input: SidebarProjectionInput): SidebarProjection {
  const chiefWorkspaces: SidebarWorkspacePlacement[] = [];
  for (const project of input.allProjects) {
    if (isHomeProjectViewKey(project.viewKey)) {
      chiefWorkspaces.push(...project.workspaces);
    }
  }

  const nonHomeProjects = input.projects.filter(
    (project) => !isHomeProjectViewKey(project.viewKey),
  );
  const pinnedGroups = splitPinnedSidebarGroups({
    projects: nonHomeProjects,
    keys: input.pinnedKeys,
    pinnedWorkspaceOrder: [...input.pinnedWorkspaceOrder],
  });
  const pinnedWorkspaces = pinnedGroups.pinnedChats;

  const activeEntries: SidebarWorkspaceEntry[] = [];
  const doneProjects: SidebarProjectEntry[] = [];

  for (const project of pinnedGroups.unpinnedProjects) {
    const donePlacements: SidebarWorkspacePlacement[] = [];
    for (const placement of project.workspaces) {
      const entry = input.workspaceEntriesByKey.get(placement.workspaceKey);
      if (entry && entry.statusBucket !== "done") {
        activeEntries.push(entry);
      } else {
        donePlacements.push(placement);
      }
    }
    if (donePlacements.length > 0) {
      doneProjects.push({
        ...project,
        workspaces: sortDoneProjectWorkspaces(donePlacements, input.workspaceEntriesByKey),
      });
    }
  }

  const activeStatusGroups = buildActiveStatusGroups(
    activeEntries,
    new Map(input.projectNamesByViewKey),
  );

  const renderedProjectViewKeys = new Set<string>();
  for (const workspace of pinnedWorkspaces) {
    renderedProjectViewKeys.add(workspace.projectViewKey);
  }
  for (const group of activeStatusGroups) {
    for (const workspace of group.rows) {
      renderedProjectViewKeys.add(workspace.projectViewKey);
    }
  }
  for (const project of doneProjects) {
    renderedProjectViewKeys.add(project.viewKey);
  }

  const projectIconTargets = resolveSidebarProjectIconTargets(
    nonHomeProjects.filter((project) => renderedProjectViewKeys.has(project.viewKey)),
  );

  const sections = [
    { workspaces: chiefWorkspaces },
    { workspaces: pinnedWorkspaces },
    ...activeStatusGroups.map((group) => ({ workspaces: group.rows })),
    ...doneProjects.map((project) => ({ workspaces: project.workspaces })),
  ];

  return {
    chiefWorkspaces,
    pinnedWorkspaces,
    activeStatusGroups,
    doneProjects,
    projectIconTargets,
    shortcutModel: buildSidebarShortcutSections({ sections }),
  };
}
