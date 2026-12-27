import { describe, expect, it } from "vitest";
import type { FetchAgentsEntry } from "@/daemon/daemon-connection";
import type { AgentSnapshotPayload } from "@/protocol/messages";
import { PARENT_AGENT_ID_LABEL } from "@/protocol/agent-labels";
import type { AgentPermissionRequest } from "@/protocol/agent-types";
import { useSessionStore } from "@/stores/session-store";
import { normalizeAgentSnapshot } from "@/utils/agent-snapshots";
import {
  isAgentArchiving,
  setAgentArchiving,
  clearArchiveAgentPending,
} from "@/hooks/use-archive-agent";
import { queryClient } from "@/data/query-client";
import { createInertDirectorySyncPorts } from "./ports";

function clearAgentArchivePendingForTest(serverId: string, agentId: string): void {
  clearArchiveAgentPending({ queryClient, serverId, agentId });
}
import { createUserMessage } from "@/timeline/stream";
import { AgentDirectoryReplica } from "./agent-replica";
import { AgentStoreProjection } from "@/runtime/directory-sync/internal/agent-store";

function createAgentPayload(
  input: Partial<Omit<AgentSnapshotPayload, "labels">> & {
    id: string;
    labels?: Record<string, string>;
  },
): AgentSnapshotPayload {
  return {
    id: input.id,
    provider: input.provider ?? "codex",
    cwd: input.cwd ?? "/repo",
    model: input.model ?? null,
    createdAt: input.createdAt ?? "2026-04-20T00:00:00.000Z",
    updatedAt: input.updatedAt ?? "2026-04-20T00:01:00.000Z",
    lastUserMessageAt: input.lastUserMessageAt ?? null,
    status: input.status ?? "idle",
    activeTurn: input.activeTurn,
    capabilities: input.capabilities ?? {
      supportsStreaming: true,
      supportsSessionPersistence: true,
      supportsDynamicModes: true,
      supportsMcpServers: true,
      supportsReasoningStream: true,
      supportsToolInvocations: true,
      supportsRewindConversation: false,
      supportsRewindFiles: false,
      supportsRewindBoth: false,
    },
    currentModeId: input.currentModeId ?? null,
    availableModes: input.availableModes ?? [],
    pendingPermissions: input.pendingPermissions ?? [],
    persistence: input.persistence ?? null,
    title: input.title ?? null,
    labels: input.labels ?? {},
  };
}

function createEntry(agent: AgentSnapshotPayload): FetchAgentsEntry {
  return {
    agent,
    project: {
      projectKey: agent.cwd,
      projectName: "repo",
      checkout: {
        cwd: agent.cwd,
        isGit: false,
        currentBranch: null,
        remoteUrl: null,
        worktreeRoot: null,
        isBySpaceOwnedWorktree: false,
        mainRepoRoot: null,
      },
    },
  };
}

function permission(id: string): AgentPermissionRequest {
  return { id, provider: "codex", name: id, kind: "tool", title: id };
}

function beginPendingSubmission(serverId: string, agentId: string): string {
  const optimisticMessageId = `client-${agentId}`;
  useSessionStore.getState().beginAgentMessageSubmission(
    serverId,
    agentId,
    createUserMessage({
      optimisticMessageId,
      text: "Run this",
      timestamp: new Date("2026-07-27T10:00:00.000Z"),
    }),
  );
  return optimisticMessageId;
}

describe("message submission authority", () => {
  it("does not settle a submission from an unrelated running transition", () => {
    const serverId = "server-running-is-not-submission-ack";
    const agentId = "agent-1";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const optimisticMessageId = beginPendingSubmission(serverId, agentId);
    const agent = createAgentPayload({ id: agentId, status: "running" });
    new AgentStoreProjection(serverId).applyDelta({
      kind: "upsert",
      agent,
      project: createEntry(agent).project,
    });

    expect(useSessionStore.getState().sessions[serverId]?.messageSubmissions.get(agentId)).toEqual([
      {
        optimisticMessageId,
        providerAcknowledged: false,
        rpcSettled: false,
      },
    ]);
    store.clearSession(serverId);
  });

  it("settles provider acknowledgement only when timeline ingestion reports it", () => {
    const serverId = "server-explicit-provider-ack";
    const agentId = "agent-1";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const optimisticMessageId = beginPendingSubmission(serverId, agentId);
    store.setAgentStreamState(serverId, agentId, {
      tail: [
        createUserMessage({
          id: "provider-message",
          messageId: "provider-message",
          optimisticMessageId,
          text: "Run this",
          timestamp: new Date("2026-07-27T10:00:01.000Z"),
        }),
      ],
      head: [],
    });

    expect(
      useSessionStore.getState().sessions[serverId]?.messageSubmissions.get(agentId)?.[0]
        ?.providerAcknowledged,
    ).toBe(false);

    store.setAgentStreamState(serverId, agentId, {
      acknowledgedOptimisticMessageIds: [optimisticMessageId],
    });

    expect(
      useSessionStore.getState().sessions[serverId]?.messageSubmissions.get(agentId)?.[0]
        ?.providerAcknowledged,
    ).toBe(true);
    store.clearSession(serverId);
  });
});

describe("replaceFetchedAgentDirectory", () => {
  it("drains a restored queue once on the first authoritative idle snapshot", () => {
    const serverId = "reload-queue";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const ids = ["ready", "busy", "starting", "unconfirmed"];
    store.setQueuedMessages(
      serverId,
      new Map(ids.slice(0, 3).map((id) => [id, [{ id: "q", text: "next", attachments: [] }]])),
    );
    store.updateFailedMessages(serverId, "unconfirmed", () => [
      { id: "f", message: "unsure", attachments: [], error: null },
    ]);
    const drained: string[] = [];
    const replica = new AgentDirectoryReplica(
      serverId,
      (id) => drained.push(id),
      () => {},
    );
    const snapshot = ids.map((id) =>
      createEntry(
        createAgentPayload({
          id,
          ...(id === "starting" ? { status: "running", activeTurn: null } : {}),
          ...(id === "busy"
            ? {
                status: "running",
                activeTurn: { turnId: "t", startedAt: "2025-01-01T00:00:00.000Z" },
              }
            : {}),
        }),
      ),
    );
    replica.commitSnapshot(snapshot, []);
    replica.commitSnapshot(snapshot, []);
    expect(drained).toEqual(["ready"]);
    store.clearSession(serverId);
  });
  it("preserves timeline initialization while replacing directory state", () => {
    const serverId = "server-initializing";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    store.setInitializingAgents(serverId, new Map([["agent", true]]));

    new AgentStoreProjection(serverId).replaceFetched([
      createEntry(createAgentPayload({ id: "agent" })),
    ]);

    expect(useSessionStore.getState().sessions[serverId]?.initializingAgents.get("agent")).toBe(
      true,
    );
    store.clearSession(serverId);
  });

  it("re-derives parentAgentId every time an agent snapshot is ingested", () => {
    const serverId = "server-1";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);

    const projection = new AgentStoreProjection(serverId);
    projection.replaceFetched([
      createEntry(
        createAgentPayload({
          id: "child-1",
          labels: { [PARENT_AGENT_ID_LABEL]: "parent-a" },
        }),
      ),
    ]);

    projection.replaceFetched([
      createEntry(
        createAgentPayload({
          id: "child-1",
          labels: { [PARENT_AGENT_ID_LABEL]: "parent-b" },
        }),
      ),
    ]);

    expect(
      useSessionStore.getState().sessions[serverId]?.agents.get("child-1")?.parentAgentId,
    ).toBe("parent-b");

    store.clearSession(serverId);
  });

  it("removes every replica-owned artifact for a removed agent", () => {
    const serverId = "server-removal";
    const agentId = "removed-agent";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const agent = {
      ...normalizeAgentSnapshot(createAgentPayload({ id: agentId }), serverId),
      projectPlacement: null,
    };
    store.setAgents(serverId, new Map([[agentId, agent]]));
    store.setAgentDetails(serverId, new Map([[agentId, agent]]));
    store.setQueuedMessages(
      serverId,
      new Map([[agentId, [{ id: "queued", text: "next", attachments: [] }]]]),
    );
    store.updateFailedMessages(serverId, agentId, () => [
      { id: "f", message: "unsure", attachments: [], error: null },
    ]);
    store.setAgentTimelineCursor(
      serverId,
      new Map([[agentId, { epoch: "epoch", startSeq: 1, endSeq: 2 }]]),
    );
    store.setPendingPermissions(
      serverId,
      new Map([
        [
          "permission",
          {
            key: "permission",
            agentId,
            request: {
              id: "permission",
              provider: agent.provider,
              name: "test-permission",
              kind: "other",
            },
          },
        ],
      ]),
    );
    store.setInitializingAgents(serverId, new Map([[agentId, true]]));
    setAgentArchiving({ queryClient, serverId, agentId, isArchiving: true });

    new AgentStoreProjection(serverId, {
      ...createInertDirectorySyncPorts(),
      archive: {
        ...createInertDirectorySyncPorts().archive,
        clearAgentPending: (targetServerId, targetAgentId) =>
          clearAgentArchivePendingForTest(targetServerId, targetAgentId),
      },
    }).applyDelta({ kind: "remove", agentId });

    const session = useSessionStore.getState().sessions[serverId];
    expect({
      agents: session?.agents.has(agentId),
      details: session?.agentDetails.has(agentId),
      queued: session?.queuedMessages.has(agentId),
      failed: session?.failedMessages.has(agentId),
      cursor: session?.agentTimelineCursor.has(agentId),
      permissions: session?.pendingPermissions.size,
      initializing: session?.initializingAgents.has(agentId),
      archivePending: isAgentArchiving({ queryClient, serverId, agentId }),
    }).toEqual({
      agents: false,
      details: false,
      queued: false,
      failed: false,
      cursor: false,
      permissions: 0,
      initializing: false,
      archivePending: false,
    });

    store.clearSession(serverId);
  });

  it("keeps newer metadata while accepting usage-only updates and prior workspace ownership", () => {
    const serverId = "server-usage";
    const agentId = "usage-agent";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    // Ownership comes from the snapshot itself now; the cwd-based lookup was removed with the
    // single-workspace-per-directory compat path. A stale delta that omits it must not clear it.
    const current = {
      ...createAgentPayload({
        id: agentId,
        title: "current",
        status: "running",
        updatedAt: "2026-07-12T11:00:00.000Z",
        lastUsage: { inputTokens: 10, outputTokens: 5 },
        pendingPermissions: [permission("current-permission")],
      }),
      workspaceId: "legacy-workspace",
    };
    const projection = new AgentStoreProjection(serverId);
    projection.applyDelta({
      kind: "upsert",
      agent: current,
      project: createEntry(current).project,
    });
    store.flushAgentLastActivity();
    setAgentArchiving({ queryClient, serverId, agentId, isArchiving: true });

    const staleResult = projection.applyDelta({
      kind: "upsert",
      agent: {
        ...current,
        workspaceId: undefined,
        title: "stale",
        status: "idle",
        updatedAt: "2026-07-12T10:00:00.000Z",
        lastUsage: { inputTokens: 20, outputTokens: 8 },
        pendingPermissions: [permission("stale-permission")],
        archivedAt: "2026-07-12T10:00:00.000Z",
      },
      project: createEntry(current).project,
    });
    store.flushAgentLastActivity();

    const state = useSessionStore.getState();
    const agent = state.sessions[serverId]?.agents.get(agentId);
    expect({
      title: agent?.title,
      status: agent?.status,
      usage: agent?.lastUsage,
      workspaceId: agent?.workspaceId,
      stoppedRunning: staleResult.stoppedRunning,
      permissions: Array.from(state.sessions[serverId]?.pendingPermissions.values() ?? []).map(
        ({ request }) => request.id,
      ),
      archivePending: isAgentArchiving({ queryClient, serverId, agentId }),
      activity: state.agentLastActivity.get(agentId)?.toISOString(),
    }).toEqual({
      title: "current",
      status: "running",
      usage: { inputTokens: 20, outputTokens: 8 },
      workspaceId: "legacy-workspace",
      stoppedRunning: false,
      permissions: ["current-permission"],
      archivePending: true,
      activity: "2026-07-12T11:00:00.000Z",
    });

    store.clearSession(serverId);
  });
});
