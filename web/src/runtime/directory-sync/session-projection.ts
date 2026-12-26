import type { DirectoryOutboxState } from "./ports";
import { useSessionStore, type SessionState } from "@/stores/session-store";

export interface SessionProjectionInput {
  session: SessionState;
  agentLastActivity: Map<string, Date>;
}

export interface SessionProjectionOutput {
  session?: SessionState;
  agentLastActivity?: Map<string, Date>;
}

export type SessionProjectionStep = (
  input: SessionProjectionInput,
) => SessionProjectionOutput | null | void;

/**
 * Collects the directory replica and session-state changes of one synchronous directory
 * operation and publishes them as a single SessionStore commit. Persistence remains the
 * caller's separate responsibility (DirectorySync persists the accepted mutations afterwards).
 */
export class DirectoryProjectionTransaction {
  private readonly steps: SessionProjectionStep[] = [];

  constructor(
    private readonly saveOutbox: (serverId: string, state: DirectoryOutboxState) => void,
  ) {}

  add(step: SessionProjectionStep): this {
    this.steps.push(step);
    return this;
  }

  commit(serverId: string): void {
    if (this.steps.length === 0) return;
    const steps = this.steps.splice(0);
    useSessionStore.setState((previous) => {
      const session = previous.sessions[serverId];
      if (!session) return previous;
      let current: SessionProjectionInput = {
        session,
        agentLastActivity: previous.agentLastActivity,
      };
      for (const step of steps) {
        const next = step(current);
        if (!next) continue;
        current = {
          session: next.session ?? current.session,
          agentLastActivity: next.agentLastActivity ?? current.agentLastActivity,
        };
      }
      const sessionChanged = current.session !== session;
      const activityChanged = current.agentLastActivity !== previous.agentLastActivity;
      if (!sessionChanged && !activityChanged) return previous;
      if (
        sessionChanged &&
        (current.session.queuedMessages !== session.queuedMessages ||
          current.session.failedMessages !== session.failedMessages)
      ) {
        this.saveOutbox(serverId, {
          queuedMessages: current.session.queuedMessages,
          failedMessages: current.session.failedMessages,
        });
      }
      return {
        ...previous,
        sessions: sessionChanged
          ? { ...previous.sessions, [serverId]: current.session }
          : previous.sessions,
        agentLastActivity: current.agentLastActivity,
      };
    });
  }
}
