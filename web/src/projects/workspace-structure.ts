import { HOME_PROJECT_VIEW_KEY, isHomeWorkspace } from "@/chief/home-workspace";
import type { ProjectDescriptor, WorkspaceDescriptor } from "@/stores/session-store";
import { projectDisplayNameFromProjectId } from "@/utils/project-display-name";

// Sidebar grouping only. No project or host placement exists for these rows.
export const NO_PROJECT_VIEW_KEY = "no-project";

export interface WorkspaceStructureHostPlacement {
  serverId: string;
  projectId: string;
  iconWorkingDir: string;
  worktreeSupport: "supported" | "unsupported" | "unknown";
  customIconRevision?: string | null;
  iconRevision?: string;
  hasActiveLocalWorkspace?: boolean;
  activeWorkspaceCount?: number;
  occupiedBranches?: string[];
}

export interface WorkspaceStructureProject {
  viewKey: string;
  projectKey: string | null;
  projectName: string;
  projectKind: WorkspaceDescriptor["projectKind"] | "unknown";
  iconWorkingDir: string;
  hosts: WorkspaceStructureHostPlacement[];
  workspaceKeys: string[];
}

export interface WorkspaceStructure {
  projects: WorkspaceStructureProject[];
}

interface WorkspaceStructureSession {
  serverId: string;
  projects: Iterable<ProjectDescriptor>;
  workspaces: Iterable<WorkspaceDescriptor>;
}

interface ProjectDraft {
  viewKey: string;
  projectKey: string | null;
  projectName: string;
  hasCustomName: boolean;
  projectKind: WorkspaceDescriptor["projectKind"];
  iconWorkingDir: string;
  hosts: Map<string, WorkspaceStructureHostPlacement>;
  workspaces: Array<{ workspaceId: string; workspaceName: string; workspaceKey: string }>;
}

function resolveWorkspaceBranchName(workspace: WorkspaceDescriptor): string {
  if (workspace.projectKind !== "git") {
    return "";
  }
  const branch =
    workspace.gitRuntime?.currentBranch?.trim() ||
    workspace.worktreeSlug?.trim() ||
    workspace.name.trim();
  return branch && branch !== "HEAD" ? branch : "";
}

function recordWorkspacePlacementOccupancy(input: {
  placement: WorkspaceStructureHostPlacement | undefined;
  workspace: WorkspaceDescriptor;
  occupiedBranchesByPlacement: Map<WorkspaceStructureHostPlacement, Set<string>>;
}): void {
  const { placement, workspace, occupiedBranchesByPlacement } = input;
  if (!placement || workspace.archivingAt) return;
  placement.activeWorkspaceCount = (placement.activeWorkspaceCount ?? 0) + 1;
  if (workspace.workspaceKind !== "worktree") {
    placement.hasActiveLocalWorkspace = true;
  }
  const branch = resolveWorkspaceBranchName(workspace);
  if (branch) {
    getOrCreate(occupiedBranchesByPlacement, placement, () => new Set()).add(branch);
  }
}

function collectSessionProjectEntries(sessions: WorkspaceStructureSession[]) {
  const projectEntries: Array<{
    serverId: string;
    project: ProjectDescriptor;
    isHomeProject: boolean;
  }> = [];
  const workspacesByServer = new Map<string, WorkspaceDescriptor[]>();
  const keyCountsByServer = new Map<string, Map<string, number>>();

  for (const session of sessions) {
    const workspaces = Array.from(session.workspaces);
    const homeProjectIds = new Set<string>();
    const nonHomeProjectIds = new Set<string>();
    for (const workspace of workspaces) {
      if (isHomeWorkspace(workspace)) {
        homeProjectIds.add(workspace.projectId);
      } else {
        nonHomeProjectIds.add(workspace.projectId);
      }
    }
    workspacesByServer.set(session.serverId, workspaces);

    for (const project of session.projects) {
      const isHomeProject =
        homeProjectIds.has(project.projectId) && !nonHomeProjectIds.has(project.projectId);
      projectEntries.push({ serverId: session.serverId, project, isHomeProject });
      const sharedKey = isHomeProject ? null : (project.projectKey ?? null);
      if (sharedKey) {
        const counts = getOrCreate(keyCountsByServer, session.serverId, () => new Map());
        counts.set(sharedKey, (counts.get(sharedKey) ?? 0) + 1);
      }
    }
  }

  return { projectEntries, workspacesByServer, keyCountsByServer };
}

/** The single app boundary that turns host-local projects into grouped display projects. */
export function buildWorkspaceStructureProjects(input: {
  sessions: WorkspaceStructureSession[];
}): WorkspaceStructureProject[] {
  const byProject = new Map<string, ProjectDraft>();
  const { projectEntries, workspacesByServer, keyCountsByServer } = collectSessionProjectEntries(
    input.sessions,
  );
  const viewKeyByServerProjectId = new Map<string, Map<string, string>>();
  const allocatedViewKeys = new Set(
    projectEntries.flatMap(({ project }) => (project.projectKey ? [project.projectKey] : [])),
  );

  allocatedViewKeys.add(NO_PROJECT_VIEW_KEY);
  const placementByServerProjectId = new Map<
    string,
    Map<string, WorkspaceStructureHostPlacement>
  >();
  const occupiedBranchesByPlacement = new Map<WorkspaceStructureHostPlacement, Set<string>>();

  for (const { serverId, project, isHomeProject } of projectEntries) {
    const { viewKey, placement } = addProjectToView({
      byProject,
      keyCountsByServer,
      allocatedViewKeys,
      serverId,
      project,
      isHomeProject,
    });
    getOrCreate(viewKeyByServerProjectId, serverId, () => new Map()).set(
      project.projectId,
      viewKey,
    );
    getOrCreate(placementByServerProjectId, serverId, () => new Map()).set(
      project.projectId,
      placement,
    );
  }

  for (const session of input.sessions) {
    const workspaces = workspacesByServer.get(session.serverId) ?? [];
    for (const workspace of workspaces) {
      const viewKey =
        workspace.projectId === ""
          ? NO_PROJECT_VIEW_KEY
          : viewKeyByServerProjectId.get(session.serverId)?.get(workspace.projectId);
      if (!viewKey) continue;
      if (viewKey === NO_PROJECT_VIEW_KEY) {
        getOrCreate(
          byProject,
          viewKey,
          (): ProjectDraft => ({
            viewKey,
            projectKey: null,
            projectName: "",
            hasCustomName: false,
            projectKind: "directory",
            iconWorkingDir: "",
            hosts: new Map<string, WorkspaceStructureHostPlacement>(),
            workspaces: [],
          }),
        );
      }
      byProject.get(viewKey)?.workspaces.push({
        workspaceId: workspace.id,
        workspaceName: workspace.name,
        workspaceKey: `${session.serverId}:${workspace.id}`,
      });
      recordWorkspacePlacementOccupancy({
        placement: placementByServerProjectId.get(session.serverId)?.get(workspace.projectId),
        workspace,
        occupiedBranchesByPlacement,
      });
    }
  }

  for (const [placement, branches] of occupiedBranchesByPlacement) {
    placement.occupiedBranches = Array.from(branches).sort();
  }

  return Array.from(byProject.values())
    .map((draft) => ({
      viewKey: draft.viewKey,
      projectKey: draft.projectKey,
      projectName: draft.projectName,
      projectKind: draft.projectKind,
      iconWorkingDir: draft.iconWorkingDir,
      hosts: Array.from(draft.hosts.values()),
      workspaceKeys: draft.workspaces
        .sort(compareWorkspaceStructureItems)
        .map((workspace) => workspace.workspaceKey),
    }))
    .sort(
      (left, right) =>
        left.projectName.localeCompare(right.projectName, undefined, {
          numeric: true,
          sensitivity: "base",
        }) || left.viewKey.localeCompare(right.viewKey),
    );
}

export function createProjectViewKey(
  identity:
    | { kind: "equivalence"; projectKey: string }
    | { kind: "placement"; serverId: string; projectId: string },
): string {
  return identity.kind === "equivalence"
    ? identity.projectKey
    : JSON.stringify([identity.serverId, identity.projectId]);
}

function allocatePlacementViewKey(
  allocatedViewKeys: Set<string>,
  serverId: string,
  projectId: string,
): string {
  const legacyKey = createProjectViewKey({ kind: "placement", serverId, projectId });
  if (!allocatedViewKeys.has(legacyKey)) {
    allocatedViewKeys.add(legacyKey);
    return legacyKey;
  }

  for (let suffix = 0; ; suffix += 1) {
    const collisionKey = JSON.stringify(["placement", serverId, projectId, suffix]);
    if (allocatedViewKeys.has(collisionKey)) continue;
    allocatedViewKeys.add(collisionKey);
    return collisionKey;
  }
}

function addProjectToView(input: {
  byProject: Map<string, ProjectDraft>;
  keyCountsByServer: Map<string, Map<string, number>>;
  allocatedViewKeys: Set<string>;
  serverId: string;
  project: ProjectDescriptor;
  isHomeProject: boolean;
}): { viewKey: string; placement: WorkspaceStructureHostPlacement } {
  const { byProject, keyCountsByServer, serverId, project, isHomeProject } = input;
  const sharedKey = isHomeProject ? null : (project.projectKey ?? null);
  const canUseSharedKey =
    sharedKey !== null &&
    sharedKey !== NO_PROJECT_VIEW_KEY &&
    keyCountsByServer.get(serverId)?.get(sharedKey) === 1;
  let viewKey: string;
  if (isHomeProject) {
    viewKey = HOME_PROJECT_VIEW_KEY;
  } else if (canUseSharedKey) {
    viewKey = createProjectViewKey({ kind: "equivalence", projectKey: sharedKey });
  } else {
    viewKey = allocatePlacementViewKey(input.allocatedViewKeys, serverId, project.projectId);
  }
  const placement: WorkspaceStructureHostPlacement = {
    serverId,
    projectId: project.projectId,
    iconWorkingDir: project.projectRootPath,
    worktreeSupport: project.projectKind === "git" ? "supported" : "unsupported",
    customIconRevision: project.projectCustomIconRevision,
    iconRevision: project.projectIconRevision,
    hasActiveLocalWorkspace: false,
    activeWorkspaceCount: 0,
    occupiedBranches: [],
  };
  const draft = byProject.get(viewKey);
  if (!draft) {
    byProject.set(viewKey, {
      viewKey,
      projectKey: sharedKey,
      projectName:
        project.projectCustomName ??
        project.projectDisplayName ??
        projectDisplayNameFromProjectId(project.projectId),
      hasCustomName: Boolean(project.projectCustomName),
      projectKind: project.projectKind,
      iconWorkingDir: project.projectRootPath,
      hosts: new Map([[serverId, placement]]),
      workspaces: [],
    });
  } else {
    if (project.projectCustomName && !draft.hasCustomName) {
      draft.projectName = project.projectCustomName;
      draft.hasCustomName = true;
    }
    draft.hosts.set(serverId, placement);
  }
  return { viewKey, placement };
}

function getOrCreate<K, V>(map: Map<K, V>, key: K, create: () => V): V {
  const existing = map.get(key);
  if (existing !== undefined) return existing;
  const value = create();
  map.set(key, value);
  return value;
}

function compareWorkspaceStructureItems(
  left: { workspaceId: string; workspaceName: string },
  right: { workspaceId: string; workspaceName: string },
): number {
  return (
    left.workspaceName.localeCompare(right.workspaceName, undefined, {
      numeric: true,
      sensitivity: "base",
    }) || left.workspaceId.localeCompare(right.workspaceId, undefined, { sensitivity: "base" })
  );
}
