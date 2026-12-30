import type {
  ProjectListRequestMessage,
  ProjectListResponseMessage,
  ProjectRemoveBlockedWorkspace,
  SessionOutboundMessage,
  WorkspaceProjectDescriptorPayload,
} from "@getpaseo/protocol/messages";
// The core module, not `daemon-client.js`: that one carries the strict codec, which lean entry
// points must not load.
import { ProjectRemoveBlockedError, type DaemonClientCore } from "../daemon-client-core.js";
import { requireHostFeature } from "../host-features/index.js";
import { toRequestOptions, type BySpaceRequestOptions } from "../request-options/index.js";

export type BySpaceProject = WorkspaceProjectDescriptorPayload;
export type BySpaceProjectListOptions = Omit<ProjectListRequestMessage, "type" | "requestId"> & {
  requestId?: string;
};
export type BySpaceProjectListResult = ProjectListResponseMessage["payload"];
export type BySpaceProjectUpdate = Extract<
  SessionOutboundMessage,
  { type: "project.update" }
>["payload"];
export type BySpaceProjectUpdateHandler = (update: BySpaceProjectUpdate) => void;

/** A workspace that stopped a project removal, and what archiving it would destroy or interrupt. */
export type BySpaceProjectRemoveBlockedWorkspace = ProjectRemoveBlockedWorkspace;

export interface BySpaceProjectRemoveOptions extends BySpaceRequestOptions {
  /** Remove even when BySpace or a plugin warns. Plugin checks do not run. */
  force?: boolean;
}

export type BySpaceProjectRemoveResult =
  | { readonly status: "removed"; readonly removedWorkspaceIds: string[] }
  | {
      /** The project was kept. */
      readonly status: "blocked";
      readonly blocked: BySpaceProjectRemoveBlockedWorkspace[];
      /** Usually empty. A warning raised during the removal leaves some already archived. */
      readonly removedWorkspaceIds: string[];
    };

export interface BySpaceProjectActions {
  list(options?: BySpaceProjectListOptions): Promise<BySpaceProjectListResult>;
  subscribe(handler: BySpaceProjectUpdateHandler): () => void;
  /** Registers a directory on the host as a project. */
  add(cwd: string, options?: BySpaceRequestOptions): Promise<BySpaceProject>;
  /** `null` returns to the name BySpace derives. */
  rename(
    projectId: string,
    customName: string | null,
    options?: BySpaceRequestOptions,
  ): Promise<{ customName: string | null }>;
  /**
   * Removes the project and archives its workspaces. Resolves to `blocked` when BySpace or a plugin
   * warns about a workspace. Waits without a deadline unless `timeoutMs` is set.
   */
  remove(
    projectId: string,
    options?: BySpaceProjectRemoveOptions,
  ): Promise<BySpaceProjectRemoveResult>;
}

/** @package */
export function createProjectActions(input: {
  client: DaemonClientCore;
  subscribeEvent: (
    event: "project.update",
    update: (message: SessionOutboundMessage) => void,
  ) => () => void;
}): BySpaceProjectActions {
  const { client, subscribeEvent } = input;
  return {
    list: (options) => client.listProjects(options),
    subscribe: (handler) =>
      subscribeEvent("project.update", (message) => {
        if (message.type === "project.update") handler(message.payload);
      }),
    add: async (cwd, options) => {
      // COMPAT(projectAdd): added in v0.1.97, drop the gate when floor >= v0.1.97.
      requireHostFeature(client, "projectAdd", "Update the host to add projects.");
      const { requestId, timeout } = toRequestOptions(options);
      const { project } = await client.addProject(cwd, requestId, timeout);
      return project;
    },
    rename: async (projectId, customName, options) => {
      const { requestId, timeout } = toRequestOptions(options);
      return client.renameProject(projectId, customName, requestId, timeout);
    },
    remove: async (projectId, options) => {
      // COMPAT(projectRemove): added in v0.1.97, drop the gate when floor >= v0.1.97.
      requireHostFeature(client, "projectRemove", "Update the host to remove projects.");
      try {
        const { removedWorkspaceIds } = await client.removeProject(projectId, {
          ...toRequestOptions(options),
          force: options?.force,
        });
        return { status: "removed", removedWorkspaceIds };
      } catch (error) {
        // Warnings are an answer, as in `workspaces.archive()`. Plugins cannot name the class.
        if (error instanceof ProjectRemoveBlockedError) {
          const { blocked, removedWorkspaceIds } = error;
          return { status: "blocked", blocked, removedWorkspaceIds };
        }
        throw error;
      }
    },
  };
}
