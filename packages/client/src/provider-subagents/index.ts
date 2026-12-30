import type { SessionOutboundMessage } from "@getpaseo/protocol/messages";
import {
  HostFeatureUnsupportedError,
  type DaemonClient,
  type FetchAgentTimelineCursor,
  type FetchAgentTimelineDirection,
  type ProviderSubagentTimelinePayload,
} from "../daemon-client.js";
import type { Own, OwnedResource } from "../connection/index.js";
import { followSubscription, type FollowedSubscription } from "../followed-subscription/index.js";
import { toRequestOptions, type BySpaceRequestOptions } from "../request-options/index.js";

type ProviderSubagentUpdate = Extract<
  SessionOutboundMessage,
  { type: "agent.provider_subagents.update" }
>["payload"];
type ProviderSubagentTimelineUpdate = Extract<ProviderSubagentUpdate, { kind: "timeline" }>;

/** A subagent the provider runs inside an agent's session. It is not a BySpace child agent. */
export type BySpaceProviderSubagent = Extract<
  ProviderSubagentUpdate,
  { kind: "upsert" }
>["subagent"];

export interface BySpaceProviderSubagentListOptions extends BySpaceRequestOptions {
  includeArchived?: boolean;
}

export interface BySpaceProviderSubagentListResult {
  readonly subagents: readonly BySpaceProviderSubagent[];
}

export interface BySpaceProviderSubagentArchiveOptions extends BySpaceRequestOptions {
  /** Archive only these. Omit for every finished subagent. */
  subagentIds?: string[];
  /** Archive only the finished subagents under this one. */
  parentSubagentId?: string | null;
}

export interface BySpaceProviderSubagentArchiveResult {
  readonly archived: ReadonlyArray<{ readonly subagentId: string; readonly archivedAt: string }>;
  readonly skippedIds: readonly string[];
}

export interface BySpaceProviderSubagentTimelineOptions extends BySpaceRequestOptions {
  direction?: FetchAgentTimelineDirection;
  cursor?: FetchAgentTimelineCursor;
  limit?: number;
}

export type BySpaceProviderSubagentTimelineResult = Omit<
  ProviderSubagentTimelinePayload,
  "requestId" | "error"
>;

export type BySpaceProviderSubagentEvent =
  | { readonly type: "upsert"; readonly subagent: BySpaceProviderSubagent }
  | {
      readonly type: "timeline";
      readonly subagentId: string;
      readonly provider: ProviderSubagentTimelineUpdate["provider"];
      readonly item: ProviderSubagentTimelineUpdate["item"];
      readonly timestamp: string;
      readonly seq: number;
      readonly epoch: string;
    }
  | { readonly type: "remove"; readonly subagentId: string }
  /** Events resume after a reconnect. Some were missed; list again. */
  | { readonly type: "subscription_restored" }
  | { readonly type: "error"; readonly error: string };

export type BySpaceProviderSubagentsSubscription = FollowedSubscription;

export interface BySpaceAgentProviderSubagentsHandle {
  list(options?: BySpaceProviderSubagentListOptions): Promise<BySpaceProviderSubagentListResult>;
  /** Archives finished subagents; running ones are reported in `skippedIds`. */
  archive(
    options?: BySpaceProviderSubagentArchiveOptions,
  ): Promise<BySpaceProviderSubagentArchiveResult>;
  timeline(
    subagentId: string,
    options?: BySpaceProviderSubagentTimelineOptions,
  ): Promise<BySpaceProviderSubagentTimelineResult>;
  /**
   * Delivers live events only. Await `ready` before `list()` so no change falls between them.
   * A subscription the host refuses delivers an `error` event and is released.
   */
  subscribe(
    handler: (event: BySpaceProviderSubagentEvent) => void,
  ): BySpaceProviderSubagentsSubscription;
}

export function createProviderSubagentsHandle(input: {
  client: DaemonClient;
  parentAgentId: string;
  own: Own;
}): BySpaceAgentProviderSubagentsHandle {
  const { client, parentAgentId, own } = input;
  return {
    list: async (options) => {
      const { subagents } = await client.listProviderSubagents(parentAgentId, {
        includeArchived: options?.includeArchived,
        ...toRequestOptions(options),
      });
      return { subagents };
    },
    archive: async (options) => {
      const { archived, skippedIds } = await client.archiveProviderSubagents(parentAgentId, {
        subagentIds: options?.subagentIds,
        parentSubagentId: options?.parentSubagentId,
        ...toRequestOptions(options),
      });
      return { archived, skippedIds };
    },
    timeline: async (subagentId, options) => {
      const {
        requestId: _requestId,
        error: _error,
        ...page
      } = await client.fetchProviderSubagentTimeline(parentAgentId, subagentId, {
        direction: options?.direction,
        cursor: options?.cursor,
        limit: options?.limit,
        ...toRequestOptions(options),
      });
      return page;
    },
    subscribe: (handler) => {
      // A host that is not connected yet has said nothing about its features; wait for it.
      const info = client.getLastServerInfoMessage();
      // COMPAT(providerSubagents): added in v0.1.107, remove gate after 2027-01-12.
      if (info && info.features?.providerSubagents !== true) {
        throw new HostFeatureUnsupportedError(
          "providerSubagents",
          "Update the host to follow provider subagents.",
        );
      }
      return own(() => subscribe(client, parentAgentId, handler));
    },
  };
}

function subscribe(
  client: DaemonClient,
  parentAgentId: string,
  handler: (event: BySpaceProviderSubagentEvent) => void,
): OwnedResource<BySpaceProviderSubagentsSubscription> {
  return followSubscription<unknown, BySpaceProviderSubagentEvent>({
    observation: client.observeEvents(["agent.provider_subagents.update"]),
    events: {
      restored: () => ({ type: "subscription_restored" }),
      update: (message) =>
        message.type === "agent.provider_subagents.update"
          ? toEvent(message.payload, parentAgentId)
          : null,
      failed: (error) => ({ type: "error", error }),
    },
    handler,
    reportError: (error) => console.error("Provider subagent subscription failed", error),
  });
}

function toEvent(
  update: ProviderSubagentUpdate,
  parentAgentId: string,
): BySpaceProviderSubagentEvent | null {
  if (update.kind === "upsert") {
    const { subagent } = update;
    return subagent.parentAgentId === parentAgentId ? { type: "upsert", subagent } : null;
  }
  if (update.parentAgentId !== parentAgentId) return null;
  if (update.kind === "remove") return { type: "remove", subagentId: update.subagentId };
  const { subagentId, provider, item, timestamp, seq, epoch } = update;
  return { type: "timeline", subagentId, provider, item, timestamp, seq, epoch };
}
