import { describe, expect, it } from "vitest";
import type { FetchAgentsEntry } from "@/daemon/daemon-connection";
import type { AgentSnapshotPayload } from "@/protocol/messages";
import { selectAgentTurnPresentation, useSessionStore } from "@/stores/session-store";
import { normalizeAgentSnapshot } from "@/utils/agent-snapshots";
import type { DirectoryReplicaMutation } from "@/runtime/replica-cache";
import {
  isWorkspaceArchiveUndoRestoringAgent,
  markWorkspaceArchiveUndoPending,
  settleWorkspaceArchiveIntent,
} from "@/contexts/session-workspace-upserts";
import { AgentDirectoryReplica } from "./agent-replica";
import { createInertDirectorySyncPorts } from "./ports";

const archivePorts = {
  ...createInertDirectorySyncPorts(),
  archive: {
    ...createInertDirectorySyncPorts().archive,
    isAgentUndoRestoring: (serverId: string, agentId: string) =>
      isWorkspaceArchiveUndoRestoringAgent({ serverId, agentId }),
  },
};

function payload(title: string): AgentSnapshotPayload {
  return {
    id: "agent",
    provider: "codex",
    cwd: "/repo",
    model: null,
    createdAt: "2026-07-17T00:00:00.000Z",
    updatedAt: "2026-07-17T00:01:00.000Z",
    lastUserMessageAt: null,
    status: "idle",
    capabilities: {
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
    currentModeId: null,
    availableModes: [],
    pendingPermissions: [],
    persistence: null,
    title,
    labels: {},
  };
}

function entry(agent: AgentSnapshotPayload): FetchAgentsEntry {
  return {
    agent,
    project: {
      projectKey: "/repo",
      projectName: "repo",
      checkout: {
        cwd: "/repo",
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

describe("AgentDirectoryReplica", () => {
  it("preserves only the sessions being optimistically restored across stale archive removals", () => {
    const serverId = "agent-replica-workspace-undo";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
      archivePorts,
    );
    replica.commitSnapshot(
      [entry(payload("restored")), entry({ ...payload("unrelated"), id: "other" })],
      [],
    );
    const intent = markWorkspaceArchiveUndoPending({
      serverId,
      workspaceId: "workspace",
      agentIds: new Set(["agent"]),
    });
    replica.applyDelta({ kind: "remove", agentId: "agent" });
    replica.archive("agent", "2026-07-17T00:02:00.000Z");
    replica.remove("agent");
    replica.applyDelta({
      kind: "upsert",
      agent: { ...payload("stale archive"), archivedAt: "2026-07-17T00:02:00.000Z" },
    });
    expect(store.getSession(serverId)?.agents.get("agent")?.title).toBe("restored");
    replica.commitSnapshot([], []);
    expect([...replica.snapshot().keys()]).toEqual(["agent"]);
    settleWorkspaceArchiveIntent(intent);
    replica.applyDelta({ kind: "remove", agentId: "agent" });
    expect([...replica.snapshot().keys()]).toEqual([]);
    store.clearSession(serverId);
  });

  it("does not let a late cache read replace newer live turn state", () => {
    const serverId = "agent-replica-late-cache";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot([entry(payload("live"))], []);
    replica.applyTurnLiveness("agent", {
      type: "stream_open",
      turn: { turnId: "turn-live", startedAt: null },
    });

    replica.commitCached(new Map([["agent", normalizeAgentSnapshot(payload("cached"), serverId)]]));

    expect(selectAgentTurnPresentation(store.getSession(serverId), "agent").turnId).toBe(
      "turn-live",
    );
    store.clearSession(serverId);
  });

  it("accepts the requested agent from the authoritative timeline after a cache miss", () => {
    const serverId = "agent-replica-cache-miss";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );

    expect(replica.submitTimelineAgent(replica.captureTimeline("agent"), payload("network"))).toBe(
      true,
    );
    expect(useSessionStore.getState().sessions[serverId]?.agents.get("agent")?.title).toBe(
      "network",
    );
    store.clearSession(serverId);
  });

  it("persists stream-only turn transitions through the agent owner", () => {
    const serverId = "agent-replica-stream-turn";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const commits: DirectoryReplicaMutation[][] = [];
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      (mutations) => commits.push([...mutations]),
    );
    replica.commitSnapshot([entry(payload("agent"))], []);
    commits.length = 0;

    replica.applyTurnLiveness("agent", {
      type: "stream_open",
      turn: { turnId: "turn-1", startedAt: new Date("2026-08-31T12:00:00.000Z") },
    });

    expect(commits).toEqual([
      [
        expect.objectContaining({
          kind: "agent",
          type: "upsert",
          id: "agent",
          value: expect.objectContaining({
            status: "idle",
            turn: {
              phase: "open",
              cancellationRequestId: null,
              turnId: "turn-1",
              startedAt: new Date("2026-08-31T12:00:00.000Z"),
            },
          }),
        }),
      ],
    ]);
    expect(selectAgentTurnPresentation(store.getSession(serverId), "agent").isActive).toBe(true);
    store.clearSession(serverId);
  });

  it("notifies the queue owner exactly once when a stream turn closes", () => {
    const serverId = "agent-replica-stream-stop";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const stopped: string[] = [];
    const replica = new AgentDirectoryReplica(
      serverId,
      (agentId) => stopped.push(agentId),
      () => undefined,
    );
    replica.commitSnapshot([entry(payload("agent"))], []);
    replica.applyTurnLiveness("agent", {
      type: "stream_open",
      turn: { turnId: "turn-1", startedAt: null },
    });

    replica.applyTurnLiveness("agent", { type: "stream_close", turnId: "turn-1" });
    replica.applyTurnLiveness("agent", { type: "stream_close", turnId: "turn-1" });

    expect(stopped).toEqual(["agent"]);
    store.clearSession(serverId);
  });

  it("preserves cancellation state when the same active turn is snapshotted", () => {
    const serverId = "agent-replica-cancellation-snapshot";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot(
      [
        entry({
          ...payload("running"),
          activeTurn: { turnId: "turn-1", startedAt: null },
        }),
      ],
      [],
    );
    replica.applyTurnLiveness("agent", { type: "cancellation_started", requestId: 7 });

    replica.applyDelta({
      kind: "upsert",
      agent: {
        ...payload("same running turn"),
        activeTurn: { turnId: "turn-1", startedAt: null },
      },
      project: entry(payload("project")).project,
    });

    expect(useSessionStore.getState().sessions[serverId]?.agents.get("agent")?.turn).toMatchObject({
      phase: "open",
      turnId: "turn-1",
      cancellationRequestId: 7,
    });

    replica.commitSnapshot(
      [
        entry({
          ...payload("same turn from refresh"),
          activeTurn: { turnId: "turn-1", startedAt: null },
        }),
      ],
      [],
    );
    expect(useSessionStore.getState().sessions[serverId]?.agents.get("agent")?.turn).toMatchObject({
      phase: "open",
      turnId: "turn-1",
      cancellationRequestId: 7,
    });
    store.clearSession(serverId);
  });

  it("uses turn liveness for stopped transitions even when protocol status disagrees", () => {
    const serverId = "agent-replica-mismatched-status";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const stopped: string[] = [];
    const replica = new AgentDirectoryReplica(
      serverId,
      (agentId) => stopped.push(agentId),
      () => undefined,
    );
    replica.commitSnapshot(
      [
        entry({
          ...payload("open despite idle"),
          activeTurn: { turnId: "turn-1", startedAt: null },
        }),
      ],
      [],
    );

    expect(useSessionStore.getState().sessions[serverId]?.agents.get("agent")).toMatchObject({
      status: "idle",
      turn: { phase: "open", turnId: "turn-1" },
    });

    replica.applyDelta({
      kind: "upsert",
      agent: { ...payload("idle turn despite running"), status: "running", activeTurn: null },
      project: entry(payload("project")).project,
    });
    replica.applyDelta({
      kind: "upsert",
      agent: { ...payload("status-only update"), status: "idle", activeTurn: null },
      project: entry(payload("project")).project,
    });

    expect(useSessionStore.getState().sessions[serverId]?.agents.get("agent")).toMatchObject({
      status: "idle",
      turn: { phase: "idle" },
    });
    expect(stopped).toEqual(["agent"]);
    store.clearSession(serverId);
  });

  it("preserves an unchanged running agent's turn identity during catch-up", () => {
    const serverId = "agent-replica-catch-up";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot(
      [
        entry({
          ...payload("running"),
          status: "running",
          activeTurn: { turnId: "turn-1", startedAt: "2026-07-17T00:01:00.000Z" },
        }),
      ],
      [],
    );

    replica.commitChanges([], [], []);

    expect(useSessionStore.getState().sessions[serverId]?.agents.get("agent")?.turn).toEqual({
      phase: "open",
      turnId: "turn-1",
      startedAt: new Date("2026-07-17T00:01:00.000Z"),
      cancellationRequestId: null,
    });
    store.clearSession(serverId);
  });

  it("keeps membership authoritative across remove, stale timeline, and re-add", () => {
    const serverId = "agent-replica";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot([entry(payload("directory"))], []);
    const directoryPlacement = useSessionStore
      .getState()
      .sessions[serverId]?.agents.get("agent")?.projectPlacement;
    expect(directoryPlacement).toBeDefined();
    const staleToken = replica.captureTimeline("agent");

    replica.remove("agent");
    expect(replica.submitTimelineAgent(staleToken, payload("stale"))).toBe(false);
    expect(useSessionStore.getState().sessions[serverId]?.agents.has("agent")).toBe(false);

    replica.applyDelta({
      kind: "upsert",
      agent: payload("re-added"),
      project: entry(payload("x")).project,
    });
    expect(replica.submitTimelineAgent(staleToken, payload("still stale"))).toBe(false);
    const currentToken = replica.captureTimeline("agent");
    expect(replica.submitTimelineAgent(currentToken, payload("current"))).toBe(true);
    expect(useSessionStore.getState().sessions[serverId]?.agents.get("agent")?.title).toBe(
      "current",
    );
    expect(
      useSessionStore.getState().sessions[serverId]?.agents.get("agent")?.projectPlacement,
    ).toEqual(directoryPlacement);
    store.clearSession(serverId);
  });

  it("commits an agent snapshot replacement and removals in one session projection", () => {
    const serverId = "agent-snapshot-atomic";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot(
      [entry(payload("kept")), entry({ ...payload("removed"), id: "removed" })],
      [],
    );
    const projections: Array<{
      agents: string[];
      details: string[];
      hydrated: boolean;
      pending: string[];
    }> = [];
    const unsubscribe = useSessionStore.subscribe((state) => {
      const session = state.sessions[serverId];
      projections.push({
        agents: [...(session?.agents.keys() ?? [])],
        details: [...(session?.agentDetails.keys() ?? [])],
        hydrated: session?.hasHydratedAgents ?? false,
        pending: [...(session?.pendingPermissions.keys() ?? [])],
      });
    });

    try {
      replica.commitSnapshot(
        [
          entry(payload("kept updated")),
          entry({
            ...payload("added"),
            id: "added",
            pendingPermissions: [
              { id: "permission-1", provider: "codex", name: "tool", kind: "tool" },
            ],
          }),
        ],
        [],
      );

      expect(projections).toEqual([
        {
          agents: ["agent", "added"],
          details: [],
          hydrated: true,
          pending: ["added:permission-1"],
        },
      ]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });

  it("commits an agent delta with its pending permissions in one session projection", () => {
    const serverId = "agent-delta-atomic";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot([entry(payload("idle"))], []);
    const projections: Array<{ title: string | null | undefined; pending: string[] }> = [];
    const unsubscribe = useSessionStore.subscribe((state) => {
      const session = state.sessions[serverId];
      projections.push({
        title: session?.agents.get("agent")?.title,
        pending: [...(session?.pendingPermissions.keys() ?? [])],
      });
    });

    try {
      replica.applyDelta({
        kind: "upsert",
        agent: {
          ...payload("updated"),
          pendingPermissions: [
            { id: "permission-2", provider: "codex", name: "tool", kind: "tool" },
          ],
        },
        project: entry(payload("project")).project,
      });

      expect(projections).toEqual([{ title: "updated", pending: ["agent:permission-2"] }]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });

  it("commits an agent delta's metadata and activity in one session projection", () => {
    const serverId = "agent-delta-activity-atomic";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot([entry(payload("idle"))], []);
    const projection = () => {
      const state = useSessionStore.getState();
      return {
        title: state.sessions[serverId]?.agents.get("agent")?.title,
        activity: state.agentLastActivity.get("agent")?.toISOString(),
      };
    };
    const projections: Array<ReturnType<typeof projection>> = [];
    const unsubscribe = useSessionStore.subscribe(() => projections.push(projection()));

    try {
      replica.applyDelta({
        kind: "upsert",
        agent: {
          ...payload("updated activity"),
          updatedAt: "2026-07-17T00:02:00.000Z",
        },
        project: entry(payload("project")).project,
      });

      expect(projection()).toEqual({
        title: "updated activity",
        activity: "2026-07-17T00:02:00.000Z",
      });
      store.flushAgentLastActivity();
      expect(projections).toEqual([
        { title: "updated activity", activity: "2026-07-17T00:02:00.000Z" },
      ]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });

  it("commits a timeline agent's permissions and activity in one session projection", () => {
    const serverId = "agent-timeline-activity-atomic";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    const token = replica.captureTimeline("agent");
    const projection = () => {
      const state = useSessionStore.getState();
      return {
        title: state.sessions[serverId]?.agents.get("agent")?.title,
        pending: [...(state.sessions[serverId]?.pendingPermissions.keys() ?? [])],
        activity: state.agentLastActivity.get("agent")?.toISOString(),
      };
    };
    const projections: Array<ReturnType<typeof projection>> = [];
    const unsubscribe = useSessionStore.subscribe(() => projections.push(projection()));

    try {
      replica.submitTimelineAgent(token, {
        ...payload("timeline agent"),
        updatedAt: "2026-07-17T00:05:00.000Z",
        pendingPermissions: [
          { id: "permission-timeline", provider: "codex", name: "tool", kind: "tool" },
        ],
      });

      expect(projection()).toEqual({
        title: "timeline agent",
        pending: ["agent:permission-timeline"],
        activity: "2026-07-17T00:05:00.000Z",
      });
      store.flushAgentLastActivity();
      expect(projections).toEqual([
        {
          title: "timeline agent",
          pending: ["agent:permission-timeline"],
          activity: "2026-07-17T00:05:00.000Z",
        },
      ]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });

  it("commits a cached agent and its activity in one session projection", () => {
    const serverId = "agent-cached-single-activity-atomic";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    const cached = normalizeAgentSnapshot(
      { ...payload("cached agent"), updatedAt: "2026-07-17T00:03:00.000Z" },
      serverId,
    );
    const token = replica.captureCache(cached.id);
    const projection = () => {
      const state = useSessionStore.getState();
      return {
        title: state.sessions[serverId]?.agents.get(cached.id)?.title,
        activity: state.agentLastActivity.get(cached.id)?.toISOString(),
      };
    };
    const projections: Array<ReturnType<typeof projection>> = [];
    const unsubscribe = useSessionStore.subscribe(() => projections.push(projection()));

    try {
      expect(replica.commitCachedAgent(token, cached)).toBe(true);

      expect(projection()).toEqual({
        title: "cached agent",
        activity: "2026-07-17T00:03:00.000Z",
      });
      store.flushAgentLastActivity();
      expect(projections).toEqual([
        { title: "cached agent", activity: "2026-07-17T00:03:00.000Z" },
      ]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });

  it("commits cached directory agents and activity in one session projection", () => {
    const serverId = "agent-cached-directory-activity-atomic";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    const cached = normalizeAgentSnapshot(
      { ...payload("cached directory"), updatedAt: "2026-07-17T00:04:00.000Z" },
      serverId,
    );
    const projection = () => {
      const state = useSessionStore.getState();
      return {
        title: state.sessions[serverId]?.agents.get(cached.id)?.title,
        activity: state.agentLastActivity.get(cached.id)?.toISOString(),
      };
    };
    const projections: Array<ReturnType<typeof projection>> = [];
    const unsubscribe = useSessionStore.subscribe(() => projections.push(projection()));

    try {
      replica.commitCached(new Map([[cached.id, cached]]));

      expect(projection()).toEqual({
        title: "cached directory",
        activity: "2026-07-17T00:04:00.000Z",
      });
      store.flushAgentLastActivity();
      expect(projections).toEqual([
        { title: "cached directory", activity: "2026-07-17T00:04:00.000Z" },
      ]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });

  it("keeps newer activity timestamps and unrelated agents across a directory delta", () => {
    const serverId = "agent-delta-activity-merge";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot(
      [entry(payload("agent")), entry({ ...payload("other"), id: "other" })],
      [],
    );
    store.setAgentLastActivityBatch(
      new Map([
        ["agent", new Date("2026-07-17T00:10:00.000Z")],
        ["other", new Date("2026-07-17T00:08:00.000Z")],
      ]),
    );
    const projections: Array<{
      title: string | null | undefined;
      agentActivity: string | undefined;
      otherActivity: string | undefined;
    }> = [];
    const unsubscribe = useSessionStore.subscribe((state) => {
      projections.push({
        title: state.sessions[serverId]?.agents.get("agent")?.title,
        agentActivity: state.agentLastActivity.get("agent")?.toISOString(),
        otherActivity: state.agentLastActivity.get("other")?.toISOString(),
      });
    });

    try {
      replica.applyDelta({
        kind: "upsert",
        agent: { ...payload("updated"), updatedAt: "2026-07-17T00:05:00.000Z" },
        project: entry(payload("project")).project,
      });

      store.flushAgentLastActivity();
      expect(projections).toEqual([
        {
          title: "updated",
          agentActivity: "2026-07-17T00:10:00.000Z",
          otherActivity: "2026-07-17T00:08:00.000Z",
        },
      ]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });

  it("keeps an in-flight cancellation and new activity in one session projection", () => {
    const serverId = "agent-delta-cancellation-activity-atomic";
    const store = useSessionStore.getState();
    store.initializeSession(serverId, null);
    const replica = new AgentDirectoryReplica(
      serverId,
      () => undefined,
      () => undefined,
    );
    replica.commitSnapshot(
      [
        entry({
          ...payload("running"),
          status: "running",
          activeTurn: { turnId: "turn-1", startedAt: "2026-07-17T00:01:00.000Z" },
        }),
      ],
      [],
    );
    replica.applyTurnLiveness("agent", { type: "cancellation_started", requestId: 7 });
    const projection = () => {
      const state = useSessionStore.getState();
      const turn = state.sessions[serverId]?.agents.get("agent")?.turn;
      return {
        title: state.sessions[serverId]?.agents.get("agent")?.title,
        activity: state.agentLastActivity.get("agent")?.toISOString(),
        phase: turn?.phase,
        cancellationRequestId: turn?.phase === "open" ? turn.cancellationRequestId : null,
      };
    };
    const projections: Array<ReturnType<typeof projection>> = [];
    const unsubscribe = useSessionStore.subscribe(() => projections.push(projection()));

    try {
      replica.applyDelta({
        kind: "upsert",
        agent: {
          ...payload("still cancelling"),
          updatedAt: "2026-07-17T00:06:00.000Z",
          status: "running",
          activeTurn: { turnId: "turn-1", startedAt: "2026-07-17T00:01:00.000Z" },
        },
        project: entry(payload("project")).project,
      });

      expect(projection()).toEqual({
        title: "still cancelling",
        activity: "2026-07-17T00:06:00.000Z",
        phase: "open",
        cancellationRequestId: 7,
      });
      store.flushAgentLastActivity();
      expect(projections).toEqual([
        {
          title: "still cancelling",
          activity: "2026-07-17T00:06:00.000Z",
          phase: "open",
          cancellationRequestId: 7,
        },
      ]);
    } finally {
      unsubscribe();
      store.clearSession(serverId);
    }
  });
});
