import type { DaemonConnection } from "@/daemon/daemon-connection";
import { type Agent, useSessionStore } from "@/stores/session-store";
import { hasRunningTaskInput } from "@/timeline/stream";
import { isRunningAgentTool } from "@/timeline/viewed-timeline-sync";
import type { StreamItem } from "@/types/stream";
import { buildWorkspaceAgentActivityIndex } from "@/utils/workspace-agent-activity";

function withoutPromptDetails(agents: Map<string, Agent>) {
  const next = new Map(agents);
  for (const [id, agent] of agents) {
    if (!agent.pendingPermissions.length && agent.attentionReason !== "permission") continue;
    const cleared: Agent = { ...agent, pendingPermissions: [] };
    if (agent.attentionReason === "permission") {
      cleared.requiresAttention = false;
      cleared.attentionReason = null;
      cleared.attentionTimestamp = null;
    }
    next.set(id, cleared);
  }
  return next;
}

// Running tools may mirror a pending question or command before the provider
// sends its permission card. Settled history keeps its original order.
function withoutRunningTools(streams: Map<string, StreamItem[]>, invalidated: Set<string>) {
  let clean: Map<string, StreamItem[]> | undefined;
  for (const [id, items] of streams) {
    if (!items.some(isRunningAgentTool)) continue;
    const remaining = items.filter((item) => !isRunningAgentTool(item));
    invalidated.add(id);
    clean ??= new Map(streams);
    clean.set(id, remaining);
  }
  return clean ?? streams;
}

export function forgetPrompts(serverId: string, connection: DaemonConnection) {
  useSessionStore.setState((state) => {
    const session = state.sessions[serverId];
    if (!session || (session.connection && session.connection !== connection)) return state;
    const agents = withoutPromptDetails(session.agents);
    const invalidated = new Set<string>();
    const agentStreamTail = withoutRunningTools(session.agentStreamTail, invalidated);
    const agentStreamHead = withoutRunningTools(session.agentStreamHead, invalidated);
    const agentTasks = new Map(session.agentTasks);
    for (const [id, tasks] of agentTasks) {
      if (!hasRunningTaskInput(tasks)) continue;
      agentTasks.delete(id);
      invalidated.add(id);
    }
    const agentTimelineCursor = new Map(session.agentTimelineCursor);
    const agentAuthoritativeHistoryApplied = new Map(session.agentAuthoritativeHistoryApplied);
    for (const id of invalidated) {
      agentTimelineCursor.delete(id);
      agentAuthoritativeHistoryApplied.delete(id);
    }
    return {
      sessions: {
        ...state.sessions,
        [serverId]: {
          ...session,
          agents,
          workspaceAgentActivity: buildWorkspaceAgentActivityIndex(
            agents,
            session.workspaceAgentActivity,
          ),
          agentDetails: withoutPromptDetails(session.agentDetails),
          agentTasks,
          agentStreamTail,
          agentStreamHead,
          agentTimelineCursor,
          agentAuthoritativeHistoryApplied,
          pendingPermissions: new Map(),
          promptAccessRevision: session.promptAccessRevision + 1,
        },
      },
    };
  });
}
