import type { SessionOutboundMessage } from "@getpaseo/protocol/messages";
import type {
  WorkspaceLabelColor,
  WorkspaceLabelDefinition,
} from "@getpaseo/protocol/workspace-labels";
import type { DaemonClient } from "../daemon-client.js";
import type { Own, OwnedResource } from "../connection/index.js";
import { followSubscription, type FollowedSubscription } from "../followed-subscription/index.js";
import { requireHostFeature } from "../host-features/index.js";
import { toRequestOptions, type BySpaceRequestOptions } from "../request-options/index.js";

export type BySpaceWorkspaceLabelColor = WorkspaceLabelColor;
export type BySpaceWorkspaceLabel = WorkspaceLabelDefinition;
export type BySpaceWorkspaceLabelsSubscription = FollowedSubscription;

export type BySpaceWorkspaceLabelUpdate =
  | {
      readonly type: "upsert";
      readonly label: BySpaceWorkspaceLabel;
      /** Set when the label was renamed. */
      readonly previousName?: string;
    }
  | { readonly type: "remove"; readonly name: string }
  /** Live delivery resumed after a reconnect; `labels` is the fresh full catalog. */
  | { readonly type: "subscription_restored"; readonly labels: readonly BySpaceWorkspaceLabel[] }
  /** The subscription failed and was released. */
  | { readonly type: "error"; readonly error: string };

export interface BySpaceWorkspaceLabelActions {
  list(options?: BySpaceRequestOptions): Promise<{ labels: BySpaceWorkspaceLabel[] }>;
  /** Renames or recolors a label everywhere it is used. */
  update(
    input: BySpaceRequestOptions & {
      name: string;
      newName?: string;
      color?: BySpaceWorkspaceLabelColor;
    },
  ): Promise<{ label: BySpaceWorkspaceLabel; affectedWorkspaceCount: number }>;
  inspectDelete(
    name: string,
    options?: BySpaceRequestOptions,
  ): Promise<{ affectedWorkspaceCount: number }>;
  delete(
    name: string,
    options?: BySpaceRequestOptions,
  ): Promise<{ affectedWorkspaceCount: number }>;
  /**
   * Delivers catalog changes, not the current catalog. Await `ready` before `list()` so no change
   * falls between them.
   */
  subscribe(
    listener: (update: BySpaceWorkspaceLabelUpdate) => void,
  ): BySpaceWorkspaceLabelsSubscription;
}

export function createWorkspaceLabelActions(input: {
  client: DaemonClient;
  own: Own;
}): BySpaceWorkspaceLabelActions {
  const { client, own } = input;
  return {
    list: async (options) => {
      requireWorkspaceLabels(client);
      const { labels } = await client.listWorkspaceLabels(toRequestOptions(options));
      return { labels };
    },
    update: async ({ name, newName, color, ...options }) => {
      requireWorkspaceLabels(client);
      const { label, affectedWorkspaceCount } = await client.updateWorkspaceLabel({
        name,
        newName,
        color,
        ...toRequestOptions(options),
      });
      return { label, affectedWorkspaceCount };
    },
    inspectDelete: async (name, options) => {
      requireWorkspaceLabels(client);
      const { affectedWorkspaceCount } = await client.inspectWorkspaceLabelDelete({
        name,
        ...toRequestOptions(options),
      });
      return { affectedWorkspaceCount };
    },
    delete: async (name, options) => {
      requireWorkspaceLabels(client);
      const { affectedWorkspaceCount } = await client.deleteWorkspaceLabel({
        name,
        ...toRequestOptions(options),
      });
      return { affectedWorkspaceCount };
    },
    subscribe: (listener) => {
      requireWorkspaceLabels(client);
      return own(() => subscribe(client, listener));
    },
  };
}

/** The host keeps an existing label's color, so `color` applies only to a name new to its catalog. */
export async function assignWorkspaceLabel(input: {
  client: DaemonClient;
  workspaceId: string;
  name: string;
  assigned: boolean;
  color?: BySpaceWorkspaceLabelColor;
}): Promise<{ labels: string[] }> {
  const { client, workspaceId, name, assigned, color = "violet" } = input;
  requireWorkspaceLabels(client);
  const result = await client.setWorkspaceLabel({
    workspaceId,
    label: { name, color },
    assigned,
  });
  return { labels: result.workspaceLabels };
}

function requireWorkspaceLabels(client: DaemonClient): void {
  // COMPAT(workspaceLabels): added in v0.5.0, remove gate after 2027-08-14.
  requireHostFeature(client, "workspaceLabels", "Update the host to use workspace labels.");
}

function subscribe(
  client: DaemonClient,
  listener: (update: BySpaceWorkspaceLabelUpdate) => void,
): OwnedResource<BySpaceWorkspaceLabelsSubscription> {
  return followSubscription<
    { labels: readonly BySpaceWorkspaceLabel[] },
    BySpaceWorkspaceLabelUpdate
  >({
    observation: client.observeWorkspaceLabels(),
    events: {
      restored: ({ labels }) => ({ type: "subscription_restored", labels }),
      update: (message) =>
        message.type === "workspace.label.update" ? toLabelUpdate(message.payload) : null,
      failed: (error) => ({ type: "error", error }),
    },
    handler: listener,
    reportError: (error) => console.error("Workspace label subscription failed", error),
  });
}

function toLabelUpdate(
  change: Extract<SessionOutboundMessage, { type: "workspace.label.update" }>["payload"],
): BySpaceWorkspaceLabelUpdate {
  if (change.kind === "remove") return { type: "remove", name: change.name };
  const { label, previousName } = change;
  return previousName === undefined
    ? { type: "upsert", label }
    : { type: "upsert", label, previousName };
}
