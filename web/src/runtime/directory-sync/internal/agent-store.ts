import equal from "fast-deep-equal";
import type { FetchAgentsEntry } from "@/daemon/daemon-connection";
import { useSessionStore, type Agent, type SessionState } from "@/stores/session-store";
import { acceptAgentDirectoryUpdate } from "@/runtime/directory-sync/agent-directory-update-policy";
import {
  buildAgentDirectoryState,
  type AgentDirectoryDelta,
} from "@/runtime/directory-sync/agent-directory-sync";
import { derivePendingPermissionKey, normalizeAgentSnapshot } from "@/utils/agent-snapshots";
import { resolveProjectPlacement } from "@/runtime/directory-sync/project-placement";
import { getInitDeferred, getInitKey, rejectInitDeferred } from "@/utils/agent-initialization";
import { reduceTurnLiveness, type TurnLivenessTransition } from "@/timeline/turn-liveness";
import { buildWorkspaceAgentActivityIndex } from "@/utils/workspace-agent-activity";
import { DirectoryProjectionTransaction } from "../session-projection";
import { createInertDirectorySyncPorts, type DirectorySyncPorts } from "../ports";

function mergeSnapshotTurn(previous: Agent | undefined, incoming: Agent): Agent {
  if (!previous) return incoming;
  const activeTurn =
    incoming.turn.phase === "open"
      ? { turnId: incoming.turn.turnId, startedAt: incoming.turn.startedAt }
      : null;
  const turn = reduceTurnLiveness(previous.turn, { type: "snapshot", activeTurn });
  return turn === incoming.turn ? incoming : { ...incoming, turn };
}

function replacePendingPermissionsForAgent(
  current: SessionState["pendingPermissions"],
  agent: Agent,
): SessionState["pendingPermissions"] {
  const pending = new Map(current);
  for (const [key, entry] of pending) if (entry.agentId === agent.id) pending.delete(key);
  for (const request of agent.pendingPermissions) {
    const key = derivePendingPermissionKey(agent.id, request);
    pending.set(key, { key, agentId: agent.id, request });
  }
  return pending;
}

function removeMapKey<Value>(current: Map<string, Value>, key: string): Map<string, Value> {
  if (!current.has(key)) return current;
  const next = new Map(current);
  next.delete(key);
  return next;
}

function mergeAgentLastActivityBatch(
  previous: Map<string, Date>,
  updates: Map<string, Date>,
): Map<string, Date> {
  if (updates.size === 0) {
    return previous.size === 0 ? previous : new Map();
  }
  let changed = false;
  for (const [agentId, timestamp] of updates) {
    const current = previous.get(agentId);
    if (!current || current.getTime() !== timestamp.getTime()) {
      changed = true;
      break;
    }
  }
  if (!changed && updates.size === previous.size) return previous;
  return new Map(updates);
}

function mergeAgentLastActivity(
  previous: Map<string, Date>,
  agents: Iterable<Agent>,
): Map<string, Date> {
  let next: Map<string, Date> | null = null;
  for (const agent of agents) {
    const current = (next ?? previous).get(agent.id);
    if (current && current.getTime() >= agent.lastActivityAt.getTime()) continue;
    next ??= new Map(previous);
    next.set(agent.id, agent.lastActivityAt);
  }
  return next ?? previous;
}

function withAgents(session: SessionState, agents: Map<string, Agent>): SessionState {
  return {
    ...session,
    agents,
    workspaceAgentActivity: buildWorkspaceAgentActivityIndex(
      agents,
      session.workspaceAgentActivity,
    ),
  };
}

export class AgentStoreProjection {
  constructor(
    private readonly serverId: string,
    private readonly ports: DirectorySyncPorts = createInertDirectorySyncPorts(),
  ) {}

  private transaction(): DirectoryProjectionTransaction {
    return new DirectoryProjectionTransaction((serverId, state) => {
      this.ports.saveOutbox(serverId, state);
    });
  }

  hasQueuedMessage(agentId: string): boolean {
    return Boolean(
      useSessionStore.getState().sessions[this.serverId]?.queuedMessages.get(agentId)?.length,
    );
  }

  snapshot(): Map<string, Agent> {
    return useSessionStore.getState().sessions[this.serverId]?.agents ?? new Map();
  }

  get(agentId: string): Agent | undefined {
    const session = useSessionStore.getState().sessions[this.serverId];
    return session?.agents.get(agentId) ?? session?.agentDetails.get(agentId);
  }

  commitCached(
    agents: Map<string, Agent>,
    transaction?: DirectoryProjectionTransaction,
  ): Map<string, Agent> {
    const merged = new Map(agents);
    for (const [agentId, agent] of this.snapshot()) merged.set(agentId, agent);
    const target = transaction ?? this.transaction();
    target.add(({ session, agentLastActivity }) => ({
      session: withAgents(session, merged),
      agentLastActivity: mergeAgentLastActivity(agentLastActivity, merged.values()),
    }));
    if (!transaction) target.commit(this.serverId);
    return merged;
  }

  accept(agent: Agent): Agent {
    return this.acceptAgent(agent, false);
  }

  acceptCachedAgent(agent: Agent): Agent {
    return this.acceptAgent(agent, true);
  }

  private acceptAgent(agent: Agent, includeActivity: boolean): Agent {
    let accepted = agent;
    const transaction = this.transaction();
    transaction.add(({ session, agentLastActivity }) => {
      const previous = session.agents.get(agent.id);
      accepted = acceptAgentDirectoryUpdate(previous, mergeSnapshotTurn(previous, agent));
      if (accepted === previous && !includeActivity) return null;
      const agents =
        accepted === previous ? session.agents : new Map(session.agents).set(agent.id, accepted);
      const nextSession = agents === session.agents ? session : withAgents(session, agents);
      return {
        ...(nextSession === session ? {} : { session: nextSession }),
        ...(includeActivity
          ? { agentLastActivity: mergeAgentLastActivity(agentLastActivity, [accepted]) }
          : {}),
      };
    });
    transaction.commit(this.serverId);
    return accepted;
  }

  acceptTimelineAgent(agent: Agent): Agent {
    let accepted = agent;
    const transaction = this.transaction();
    transaction.add(({ session, agentLastActivity }) => {
      const previous = session.agents.get(agent.id);
      accepted = acceptAgentDirectoryUpdate(previous, mergeSnapshotTurn(previous, agent));
      const agents =
        accepted === previous ? session.agents : new Map(session.agents).set(agent.id, accepted);
      const pendingPermissions = replacePendingPermissionsForAgent(
        session.pendingPermissions,
        accepted,
      );
      const nextSession = agents === session.agents ? session : withAgents(session, agents);
      return {
        session: { ...nextSession, pendingPermissions },
        agentLastActivity: mergeAgentLastActivity(agentLastActivity, [accepted]),
      };
    });
    transaction.commit(this.serverId);
    return accepted;
  }

  applyDelta(delta: AgentDirectoryDelta): {
    agentId: string;
    stoppedRunning: boolean;
    agent?: Agent;
  } {
    if (delta.kind === "remove") {
      this.remove(delta.agentId);
      return { agentId: delta.agentId, stoppedRunning: false };
    }
    const normalized = normalizeAgentSnapshot(delta.agent, this.serverId);
    let previous: Agent | undefined;
    let accepted: Agent = normalized;
    const transaction = this.transaction();
    transaction.add(({ session, agentLastActivity }) => {
      previous = session.agents.get(normalized.id) ?? session.agentDetails.get(normalized.id);
      const incoming: Agent = {
        ...normalized,
        workspaceId: normalized.workspaceId ?? previous?.workspaceId,
        projectPlacement:
          resolveProjectPlacement({ projectPlacement: delta.project, cwd: normalized.cwd }) ??
          previous?.projectPlacement,
      };
      accepted = acceptAgentDirectoryUpdate(previous, mergeSnapshotTurn(previous, incoming));
      const agents =
        accepted === previous ? session.agents : new Map(session.agents).set(accepted.id, accepted);
      const pendingPermissions = replacePendingPermissionsForAgent(
        session.pendingPermissions,
        accepted,
      );
      const nextSession = agents === session.agents ? session : withAgents(session, agents);
      return {
        session: { ...nextSession, pendingPermissions },
        agentLastActivity: mergeAgentLastActivity(agentLastActivity, [accepted]),
      };
    });
    transaction.commit(this.serverId);
    if (accepted.archivedAt) {
      this.ports.archive.clearAgentPending(this.serverId, accepted.id);
    }
    return {
      agentId: accepted.id,
      stoppedRunning: previous?.turn.phase === "open" && accepted.turn.phase === "idle",
      agent: accepted,
    };
  }

  replaceFetched(
    entries: FetchAgentsEntry[],
    transaction?: DirectoryProjectionTransaction,
  ): Map<string, Agent> {
    const { agents: fetched, pendingPermissions } = buildAgentDirectoryState({
      serverId: this.serverId,
      entries,
    });
    for (const fetchedAgent of fetched.values()) {
      if (fetchedAgent.archivedAt) {
        this.ports.archive.clearAgentPending(this.serverId, fetchedAgent.id);
      }
    }
    const current = useSessionStore.getState().sessions[this.serverId]?.agents ?? new Map();
    const updatedAgents = new Map<string, Agent>();
    for (const [agentId, fetchedAgent] of fetched) {
      const existing = current.get(agentId);
      const merged = mergeSnapshotTurn(existing, fetchedAgent);
      updatedAgents.set(agentId, existing && equal(existing, merged) ? existing : merged);
    }
    const target = transaction ?? this.transaction();
    target.add(({ session, agentLastActivity }) => {
      const agents = updatedAgents;
      let agentDetails = session.agentDetails;
      let nextDetails: Map<string, Agent> | null = null;
      for (const agentId of agents.keys()) {
        if (!agentDetails.has(agentId)) continue;
        nextDetails ??= new Map(agentDetails);
        nextDetails.delete(agentId);
      }
      if (nextDetails) agentDetails = nextDetails;
      const nextActivity = mergeAgentLastActivityBatch(
        agentLastActivity,
        new Map(Array.from(agents.values(), (agent) => [agent.id, agent.lastActivityAt])),
      );
      return {
        session: {
          ...session,
          agents,
          agentDetails,
          pendingPermissions: new Map(pendingPermissions),
          hasHydratedAgents: true,
          workspaceAgentActivity: buildWorkspaceAgentActivityIndex(
            agents,
            session.workspaceAgentActivity,
          ),
        },
        agentLastActivity: nextActivity,
      };
    });
    if (!transaction) target.commit(this.serverId);
    return updatedAgents;
  }

  replacePendingPermissions(agent: Agent): void {
    const transaction = this.transaction();
    transaction.add(({ session }) => ({
      session: {
        ...session,
        pendingPermissions: replacePendingPermissionsForAgent(session.pendingPermissions, agent),
      },
    }));
    transaction.commit(this.serverId);
  }

  remove(agentId: string, transaction?: DirectoryProjectionTransaction): void {
    this.ports.archive.clearAgentPending(this.serverId, agentId);
    this.ports.draft.clearAgentDraft(this.serverId, agentId);
    const target = transaction ?? this.transaction();
    target.add(({ session, agentLastActivity }) => {
      let next = session;
      let changed = false;
      const patch = (fields: Partial<SessionState>) => {
        next = { ...next, ...fields };
        changed = true;
      };
      const agents = removeMapKey(next.agents, agentId);
      if (agents !== next.agents) {
        patch({
          agents,
          workspaceAgentActivity: buildWorkspaceAgentActivityIndex(
            agents,
            next.workspaceAgentActivity,
          ),
        });
      }
      const agentDetails = removeMapKey(next.agentDetails, agentId);
      if (agentDetails !== next.agentDetails) patch({ agentDetails });
      const queuedMessages = removeMapKey(next.queuedMessages, agentId);
      if (queuedMessages !== next.queuedMessages) patch({ queuedMessages });
      const failed = next.failedMessages.get(agentId);
      if (failed && failed.length > 0) {
        const failedMessages = new Map(next.failedMessages);
        failedMessages.delete(agentId);
        patch({ failedMessages });
      }
      const agentTimelineCursor = removeMapKey(next.agentTimelineCursor, agentId);
      if (agentTimelineCursor !== next.agentTimelineCursor) patch({ agentTimelineCursor });
      const initializingAgents = removeMapKey(next.initializingAgents, agentId);
      if (initializingAgents !== next.initializingAgents) patch({ initializingAgents });
      let pendingChanged = false;
      const pendingPermissions = new Map(next.pendingPermissions);
      for (const [key, pending] of pendingPermissions) {
        if (pending.agentId === agentId) {
          pendingPermissions.delete(key);
          pendingChanged = true;
        }
      }
      if (pendingChanged) patch({ pendingPermissions });
      if (next.agentAuthoritativeHistoryApplied.get(agentId) ?? false) {
        const agentAuthoritativeHistoryApplied = new Map(next.agentAuthoritativeHistoryApplied);
        agentAuthoritativeHistoryApplied.delete(agentId);
        patch({ agentAuthoritativeHistoryApplied });
      }
      const agentStreamTail = removeMapKey(next.agentStreamTail, agentId);
      if (agentStreamTail !== next.agentStreamTail) patch({ agentStreamTail });
      const agentStreamHead = removeMapKey(next.agentStreamHead, agentId);
      if (agentStreamHead !== next.agentStreamHead) patch({ agentStreamHead });
      let nextActivity = agentLastActivity;
      if (agentLastActivity.has(agentId)) {
        nextActivity = new Map(agentLastActivity);
        nextActivity.delete(agentId);
      }
      if (!changed && nextActivity === agentLastActivity) return null;
      return { session: next, agentLastActivity: nextActivity };
    });
    if (!transaction) target.commit(this.serverId);
    const initKey = getInitKey(this.serverId, agentId);
    if (getInitDeferred(initKey)) {
      rejectInitDeferred(initKey, new Error("Agent was removed during initialization"));
    }
  }

  archive(agentId: string, archivedAt: string): Agent | null {
    let archived: Agent | null = null;
    const transaction = this.transaction();
    transaction.add(({ session }) => {
      const agent = session.agents.get(agentId);
      if (!agent) return null;
      archived = {
        ...agent,
        turn: { phase: "idle", cancellationRequestId: null },
        archivedAt: new Date(archivedAt),
      };
      const agents = new Map(session.agents);
      agents.set(agentId, archived);
      return { session: withAgents(session, agents) };
    });
    transaction.commit(this.serverId);
    return archived;
  }

  applyTurn(
    agentId: string,
    transition: TurnLivenessTransition | readonly TurnLivenessTransition[],
  ): Agent | null {
    const transitions = Array.isArray(transition) ? transition : [transition];
    let accepted: Agent | null = null;
    const transaction = this.transaction();
    transaction.add(({ session }) => {
      const agent = session.agents.get(agentId);
      if (!agent) return null;
      const turn = transitions.reduce(reduceTurnLiveness, agent.turn);
      if (turn === agent.turn) return null;
      accepted = { ...agent, turn };
      const agents = new Map(session.agents);
      agents.set(agentId, accepted);
      return { session: withAgents(session, agents) };
    });
    transaction.commit(this.serverId);
    return accepted;
  }
}
