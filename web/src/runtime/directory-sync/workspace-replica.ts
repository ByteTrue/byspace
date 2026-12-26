import equal from "fast-deep-equal";
import type { ScriptStatusUpdateMessage, SessionOutboundMessage } from "@/protocol/messages";
import {
  normalizeProjectDescriptor,
  normalizeWorkspaceDescriptor,
  preserveMapIdentity,
  preserveWorkspaceDescriptorIdentity,
  type ProjectDescriptor,
  type WorkspaceDescriptor,
  type WorkspaceRestoreStatus,
} from "@/stores/session-store";
import { useWorkspaceSetupStore } from "@/stores/workspace-setup-store";
import {
  clearWorkspaceArchivePending,
  confirmWorkspaceArchiveUndo,
  isWorkspaceArchiveUndoPending,
  shouldSuppressWorkspaceForLocalArchive,
} from "@/contexts/session-workspace-upserts";
import { resolveWorkspaceMapKeyByIdentity } from "@/utils/workspace-identity";
import type { DirectoryReplicaMutation } from "@/runtime/replica-cache";
import { DirectoryProjectionTransaction, type SessionProjectionStep } from "./session-projection";

export type WorkspaceDirectoryDelta =
  | Extract<SessionOutboundMessage, { type: "workspace_update" | "project.update" }>["payload"]
  | { kind: "script_status"; update: ScriptStatusUpdateMessage["payload"] };

export interface WorkspaceDirectorySnapshot {
  workspaces: Map<string, WorkspaceDescriptor>;
  projects: Map<string, ProjectDescriptor>;
  syncCursors?: Partial<
    Record<"projects" | "workspaces", { generation: string; afterSeq: number }>
  >;
  syncModes?: Partial<Record<"projects" | "workspaces", "snapshot" | "changes">>;
  touchedWorkspaceIds?: Set<string>;
  touchedProjectIds?: Set<string>;
}

function mergeWorkspacesStep(workspaces: readonly WorkspaceDescriptor[]): SessionProjectionStep {
  return ({ session }) => {
    let next: Map<string, WorkspaceDescriptor> | null = null;
    let nextRestoring: Map<string, WorkspaceRestoreStatus> | null = null;
    for (const workspace of workspaces) {
      if (session.restoringWorkspaces.has(workspace.id)) {
        nextRestoring ??= new Map(session.restoringWorkspaces);
        nextRestoring.delete(workspace.id);
      }
      const currentWorkspaces = next ?? session.workspaces;
      const existing = currentWorkspaces.get(workspace.id);
      const nextWorkspace = preserveWorkspaceDescriptorIdentity(workspace, existing);
      if (existing === nextWorkspace) continue;
      next ??= new Map(session.workspaces);
      next.set(workspace.id, nextWorkspace);
    }
    const nextWorkspaces = next ?? session.workspaces;
    const nextRestoringWorkspaces = nextRestoring ?? session.restoringWorkspaces;
    if (
      nextWorkspaces === session.workspaces &&
      nextRestoringWorkspaces === session.restoringWorkspaces
    ) {
      return null;
    }
    return {
      session: {
        ...session,
        workspaces: nextWorkspaces,
        restoringWorkspaces: nextRestoringWorkspaces,
      },
    };
  };
}

function removeWorkspaceStep(workspaceId: string): SessionProjectionStep {
  return ({ session }) => {
    const workspaceKey = resolveWorkspaceMapKeyByIdentity({
      workspaces: session.workspaces,
      workspaceId,
    });
    if (!workspaceKey) return null;
    const workspaces = new Map(session.workspaces);
    workspaces.delete(workspaceKey);
    return { session: { ...session, workspaces } };
  };
}

function upsertProjectStep(project: ProjectDescriptor): SessionProjectionStep {
  return ({ session }) => {
    if (equal(session.projects.get(project.projectId), project)) return null;
    const projects = new Map(session.projects);
    projects.set(project.projectId, project);
    return { session: { ...session, projects } };
  };
}

function removeProjectStep(projectId: string): SessionProjectionStep {
  return ({ session }) => {
    if (!session.projects.has(projectId)) return null;
    const projects = new Map(session.projects);
    projects.delete(projectId);
    return { session: { ...session, projects } };
  };
}

export class WorkspaceDirectoryReplica {
  private workspaces = new Map<string, WorkspaceDescriptor>();
  private projects = new Map<string, ProjectDescriptor>();
  private workspaceIdsByProject = new Map<string, Set<string>>();

  constructor(private readonly serverId: string) {}

  applyDelta(delta: WorkspaceDirectoryDelta): DirectoryReplicaMutation[] {
    const transaction = new DirectoryProjectionTransaction();
    const mutations = this.applyDeltaInto(delta, transaction);
    transaction.commit(this.serverId);
    return mutations;
  }

  commitCached(
    input: {
      workspaces: Map<string, WorkspaceDescriptor>;
      projects: Map<string, ProjectDescriptor>;
    },
    transaction?: DirectoryProjectionTransaction,
  ): void {
    const target = transaction ?? new DirectoryProjectionTransaction();
    this.replace(
      {
        workspaces: new Map([...input.workspaces, ...this.workspaces]),
        projects: new Map([...input.projects, ...this.projects]),
      },
      target,
    );
    target.add(({ session }) =>
      session.hasWorkspaceDirectorySnapshot
        ? null
        : { session: { ...session, hasWorkspaceDirectorySnapshot: true } },
    );
    if (!transaction) target.commit(this.serverId);
  }

  commitCachedWorkspace(
    workspace: WorkspaceDescriptor,
    project: ProjectDescriptor | undefined,
  ): void {
    if (shouldSuppressWorkspaceForLocalArchive({ serverId: this.serverId, workspace })) return;
    const transaction = new DirectoryProjectionTransaction();
    if (project) this.setProject(project, transaction);
    this.setWorkspace(workspace, transaction);
    transaction.commit(this.serverId);
  }

  commitSnapshot(
    snapshot: WorkspaceDirectorySnapshot,
    deltas: readonly WorkspaceDirectoryDelta[],
  ): DirectoryReplicaMutation[] {
    const transaction = new DirectoryProjectionTransaction();
    this.replace(snapshot, transaction);
    const mutations = deltas.flatMap((delta) => this.applyDeltaInto(delta, transaction));
    transaction.add(({ session }) =>
      session.hasHydratedWorkspaces
        ? null
        : { session: { ...session, hasHydratedWorkspaces: true } },
    );
    transaction.commit(this.serverId);
    return mutations;
  }

  snapshot(): WorkspaceDirectorySnapshot {
    return { workspaces: this.workspaces, projects: this.projects };
  }

  acceptWorkspaces(workspaces: readonly WorkspaceDescriptor[]): DirectoryReplicaMutation[] {
    const transaction = new DirectoryProjectionTransaction();
    const mutations = workspaces.flatMap((workspace) =>
      this.upsertWorkspace(workspace, transaction),
    );
    transaction.commit(this.serverId);
    return mutations;
  }

  acceptProject(project: ProjectDescriptor): DirectoryReplicaMutation[] {
    const transaction = new DirectoryProjectionTransaction();
    this.setProject(project, transaction);
    transaction.commit(this.serverId);
    return [{ kind: "project", type: "upsert", id: project.projectId, value: project }];
  }

  removeWorkspaceSnapshot(workspaceId: string): DirectoryReplicaMutation[] {
    const transaction = new DirectoryProjectionTransaction();
    this.deleteWorkspace(workspaceId, transaction);
    transaction.commit(this.serverId);
    return [{ kind: "workspace", type: "delete", id: workspaceId }];
  }

  private applyDeltaInto(
    delta: WorkspaceDirectoryDelta,
    transaction: DirectoryProjectionTransaction,
  ): DirectoryReplicaMutation[] {
    if (delta.kind === "script_status") return this.applyScriptStatus(delta.update, transaction);
    if ("projectId" in delta || "project" in delta)
      return this.applyProjectDelta(delta, transaction);
    if (delta.kind === "remove") return this.removeWorkspace(delta, transaction);
    if (!delta.workspace.archivingAt) {
      confirmWorkspaceArchiveUndo({ serverId: this.serverId, workspaceId: delta.workspace.id });
    }
    return this.upsertWorkspace(normalizeWorkspaceDescriptor(delta.workspace), transaction);
  }

  private replace(
    snapshot: WorkspaceDirectorySnapshot,
    transaction: DirectoryProjectionTransaction,
  ): void {
    const workspaces = new Map<string, WorkspaceDescriptor>();
    for (const [workspaceId, workspace] of snapshot.workspaces) {
      if (!shouldSuppressWorkspaceForLocalArchive({ serverId: this.serverId, workspace })) {
        workspaces.set(workspaceId, workspace);
      }
    }
    for (const [workspaceId, workspace] of this.workspaces) {
      if (isWorkspaceArchiveUndoPending({ serverId: this.serverId, workspaceId })) {
        workspaces.set(workspaceId, workspace);
      }
    }
    this.workspaces = workspaces;
    this.projects = new Map(snapshot.projects);
    this.rebuildProjectIndex();
    const nextWorkspaces = this.workspaces;
    const nextProjects = this.projects;
    transaction.add(({ session }) => {
      const nextSessionWorkspaces = preserveMapIdentity(session.workspaces, nextWorkspaces);
      const nextSessionProjects = preserveMapIdentity(session.projects, nextProjects);
      if (
        nextSessionWorkspaces === session.workspaces &&
        nextSessionProjects === session.projects
      ) {
        return null;
      }
      return {
        session: {
          ...session,
          workspaces: nextSessionWorkspaces,
          projects: nextSessionProjects,
        },
      };
    });
  }

  private applyScriptStatus(
    update: ScriptStatusUpdateMessage["payload"],
    transaction: DirectoryProjectionTransaction,
  ): DirectoryReplicaMutation[] {
    const workspaceId = resolveWorkspaceMapKeyByIdentity({
      workspaces: this.workspaces,
      workspaceId: update.workspaceId,
    });
    const workspace = workspaceId ? this.workspaces.get(workspaceId) : undefined;
    if (!workspace || equal(workspace.scripts, update.scripts)) return [];
    const next = { ...workspace, scripts: update.scripts.map((script) => ({ ...script })) };
    this.setWorkspace(next, transaction);
    return [{ kind: "workspace", type: "upsert", id: next.id, value: next }];
  }

  private applyProjectDelta(
    delta: Extract<SessionOutboundMessage, { type: "project.update" }>["payload"],
    transaction: DirectoryProjectionTransaction,
  ): DirectoryReplicaMutation[] {
    if (delta.kind === "remove") {
      const mutations: DirectoryReplicaMutation[] = [
        { kind: "project", type: "delete", id: delta.projectId },
      ];
      this.projects.delete(delta.projectId);
      transaction.add(removeProjectStep(delta.projectId));
      for (const workspaceId of this.workspaceIdsByProject.get(delta.projectId) ?? []) {
        this.deleteWorkspace(workspaceId, transaction);
        mutations.push({ kind: "workspace", type: "delete", id: workspaceId });
      }
      return mutations;
    }

    const project = normalizeProjectDescriptor(delta.project);
    this.setProject(project, transaction);
    const mutations: DirectoryReplicaMutation[] = [
      { kind: "project", type: "upsert", id: project.projectId, value: project },
    ];
    for (const workspaceId of this.workspaceIdsByProject.get(project.projectId) ?? []) {
      const workspace = this.workspaces.get(workspaceId);
      if (!workspace) continue;
      const next = {
        ...workspace,
        projectDisplayName: project.projectDisplayName,
        projectCustomName: project.projectCustomName,
        projectCustomIconRevision: project.projectCustomIconRevision,
        projectRootPath: project.projectRootPath,
        projectKind: project.projectKind,
      };
      this.setWorkspace(next, transaction);
      mutations.push({ kind: "workspace", type: "upsert", id: next.id, value: next });
    }
    return mutations;
  }

  private removeWorkspace(
    delta: Extract<SessionOutboundMessage, { type: "workspace_update" }>["payload"] & {
      kind: "remove";
    },
    transaction: DirectoryProjectionTransaction,
  ): DirectoryReplicaMutation[] {
    if (isWorkspaceArchiveUndoPending({ serverId: this.serverId, workspaceId: delta.id }))
      return [];
    this.deleteWorkspace(delta.id, transaction);
    const mutations: DirectoryReplicaMutation[] = [
      { kind: "workspace", type: "delete", id: delta.id },
    ];
    if (delta.emptyProject) {
      const project = normalizeProjectDescriptor(delta.emptyProject);
      this.setProject(project, transaction);
      mutations.push({ kind: "project", type: "upsert", id: project.projectId, value: project });
    }
    if (delta.removedProjectId) {
      this.projects.delete(delta.removedProjectId);
      transaction.add(removeProjectStep(delta.removedProjectId));
      mutations.push({ kind: "project", type: "delete", id: delta.removedProjectId });
    }
    clearWorkspaceArchivePending({ serverId: this.serverId, workspaceId: delta.id });
    useWorkspaceSetupStore
      .getState()
      .removeWorkspace({ serverId: this.serverId, workspaceId: delta.id });
    return mutations;
  }

  private upsertWorkspace(
    workspace: WorkspaceDescriptor,
    transaction: DirectoryProjectionTransaction,
  ): DirectoryReplicaMutation[] {
    const undoPending = isWorkspaceArchiveUndoPending({
      serverId: this.serverId,
      workspaceId: workspace.id,
    });
    if (undoPending && workspace.archivingAt) return [];
    if (shouldSuppressWorkspaceForLocalArchive({ serverId: this.serverId, workspace })) {
      if (!this.workspaces.has(workspace.id)) return [];
      this.deleteWorkspace(workspace.id, transaction);
      return [{ kind: "workspace", type: "delete", id: workspace.id }];
    }
    this.setWorkspace(workspace, transaction);
    return [{ kind: "workspace", type: "upsert", id: workspace.id, value: workspace }];
  }

  private setWorkspace(
    workspace: WorkspaceDescriptor,
    transaction: DirectoryProjectionTransaction,
  ): void {
    const previous = this.workspaces.get(workspace.id);
    if (previous?.projectId !== workspace.projectId) {
      this.workspaceIdsByProject.get(previous?.projectId ?? "")?.delete(workspace.id);
    }
    this.workspaces.set(workspace.id, workspace);
    const projectWorkspaces = this.workspaceIdsByProject.get(workspace.projectId) ?? new Set();
    projectWorkspaces.add(workspace.id);
    this.workspaceIdsByProject.set(workspace.projectId, projectWorkspaces);
    transaction.add(mergeWorkspacesStep([workspace]));
  }

  private deleteWorkspace(workspaceId: string, transaction: DirectoryProjectionTransaction): void {
    const workspace = this.workspaces.get(workspaceId);
    if (workspace) this.workspaceIdsByProject.get(workspace.projectId)?.delete(workspaceId);
    this.workspaces.delete(workspaceId);
    transaction.add(removeWorkspaceStep(workspaceId));
  }

  private setProject(
    project: ProjectDescriptor,
    transaction: DirectoryProjectionTransaction,
  ): void {
    this.projects.set(project.projectId, project);
    transaction.add(upsertProjectStep(project));
  }

  private rebuildProjectIndex(): void {
    this.workspaceIdsByProject = new Map();
    for (const workspace of this.workspaces.values()) {
      const workspaceIds = this.workspaceIdsByProject.get(workspace.projectId) ?? new Set();
      workspaceIds.add(workspace.id);
      this.workspaceIdsByProject.set(workspace.projectId, workspaceIds);
    }
  }
}
