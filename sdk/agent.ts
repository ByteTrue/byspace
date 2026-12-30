import { ToolPolicySchema } from "../web/src/protocol/domains/agent-payloads.js";
import { DeliveryUnconfirmedError } from "../web/src/daemon/delivery-error.js";
import { UnconfirmedDelivery } from "./agent-types.js";
import type { DaemonConnection } from "../web/src/daemon/daemon-connection.js";
import type { AgentClient } from "./agent-types.js";

function requireId(id: string) {
  if (!id.trim() || id !== id.trim()) throw new Error("Expected an exact identifier");
}

export function createAgentClient(
  connection: DaemonConnection,
  subscriptions: Set<() => void>,
): AgentClient {
  const agent = connection.agent;
  function requireOpen() {
    if (connection.getConnectionState().status === "disposed") throw new Error("Client closed");
  }

  const api: AgentClient = {
    follow(agentId, initial, listener, onError) {
      requireOpen();
      requireId(agentId);
      let cursor = { ...initial };
      let dirty = false;
      let running = false;
      let active = true;
      let synced = false;
      // Live frames can be partial or overlap a page. Only publish committed history.
      async function drain() {
        if (running || !synced || !active) return;
        running = true;
        try {
          while (dirty) {
            if (!active || !synced) return;
            dirty = false;
            const page = await api.timeline(agentId, { direction: "after", cursor, limit: 100 });
            if (!active || !synced) return;
            if (page.endCursor) cursor = { ...page.endCursor };
            else if (page.reset) cursor = { epoch: page.epoch, seq: 0 };
            dirty ||= page.hasNewer && page.entries.length > 0;
            if (page.entries.length || page.reset || page.gap) listener(page);
          }
        } catch (error) {
          if (active && synced) {
            dispose();
            onError(error);
            throw error;
          }
        } finally {
          running = false;
        }
      }
      function wake() {
        dirty = true;
        void drain().catch(() => {});
      }
      let demand = agent.subscribeAgentTimeline(agentId, wake);
      async function resume() {
        const current = demand;
        await current.ready;
        if (!active || current !== demand) return;
        synced = true;
        dirty = true;
        await drain();
      }
      let reconnecting = false;
      const stopStatus = connection.subscribeConnectionStatus(({ status }) => {
        if (status === "disconnected") {
          synced = false;
          reconnecting = true;
          demand();
        }
        if (status === "connected" && active && reconnecting) {
          reconnecting = false;
          demand = agent.subscribeAgentTimeline(agentId, wake);
          void resume().catch((error) => {
            if (active) {
              dispose();
              onError(error);
            }
          });
        }
      });
      function dispose() {
        if (!active) return;
        active = false;
        subscriptions.delete(dispose);
        stopStatus();
        demand();
      }
      subscriptions.add(dispose);
      const ready = resume();
      void ready.catch(dispose);
      return { ready, dispose };
    },
    observeChild(parentAgentId, subagentId, listener) {
      requireOpen();
      requireId(parentAgentId);
      requireId(subagentId);
      const demand = agent.subscribeAgentTimeline(parentAgentId, () => {});
      const stop = connection.on("agent.provider_subagents.update", ({ payload }) => {
        if (
          payload.kind === "timeline" &&
          payload.parentAgentId === parentAgentId &&
          payload.subagentId === subagentId
        )
          listener(payload);
      });
      function dispose() {
        if (subscriptions.delete(dispose)) {
          stop();
          demand();
        }
      }
      subscriptions.add(dispose);
      void demand.ready.catch(dispose);
      return { ready: demand.ready, dispose };
    },
    async send(agentId, text, options) {
      requireId(agentId);
      const { messageId } = options;
      requireId(messageId);
      try {
        await agent.sendAgentMessage(agentId, text, options);
      } catch (error) {
        if (error instanceof DeliveryUnconfirmedError)
          throw new UnconfirmedDelivery(agentId, messageId);
        throw error;
      }
    },
    async receipt(agentId, messageId) {
      requireId(agentId);
      requireId(messageId);
      return agent.getMessageReceipt(agentId, messageId);
    },
    async interrupt(agentId) {
      requireId(agentId);
      await agent.cancelAgent(agentId);
    },
    async timeline(agentId, options) {
      requireId(agentId);
      const page = await agent.fetchAgentTimeline(agentId, { ...options, projection: "canonical" });
      if (page.agentId !== agentId || (page.agent && page.agent.id !== agentId))
        throw new Error("Unexpected timeline owner");
      return page;
    },
    async children(parentAgentId) {
      requireId(parentAgentId);
      const page = await agent.listProviderSubagents(parentAgentId);
      if (
        page.parentAgentId !== parentAgentId ||
        page.subagents.some((child) => child.parentAgentId !== parentAgentId)
      )
        throw new Error("Unexpected child owner");
      return page.subagents;
    },
    async childTimeline(parentAgentId, subagentId, options) {
      requireId(parentAgentId);
      requireId(subagentId);
      const page = await agent.fetchProviderSubagentTimeline(parentAgentId, subagentId, options);
      if (page.parentAgentId !== parentAgentId || page.subagentId !== subagentId)
        throw new Error("Unexpected child timeline owner");
      return page;
    },
    async answer(agentId, requestId, response) {
      requireId(agentId);
      requireId(requestId);
      await agent.respondToPermissionAndWait(agentId, requestId, response);
    },
    async clearAttention(agentId) {
      requireId(agentId);
      await agent.clearAgentAttention(agentId);
    },
    async setMode(agentId, modeId, expectedProvider) {
      requireId(agentId);
      requireId(expectedProvider);
      await agent.setAgentMode(agentId, modeId, { expectedProvider });
    },
    sessions: (input) => agent.fetchRecentProviderSessions(input),
    async import(input) {
      requireId(input.workspaceId);
      requireId(input.providerId);
      requireId(input.providerHandleId);
      const snapshot = await agent.importAgent(input);
      if (snapshot.workspaceId !== input.workspaceId || snapshot.provider !== input.providerId)
        throw new Error("Unexpected import owner");
      return snapshot;
    },
    async wait(agentId, { timeout = 60000, signal } = {}) {
      requireId(agentId);
      if (!Number.isSafeInteger(timeout) || timeout <= 0 || timeout > 2_147_483_647 - 5_000)
        throw new RangeError("Invalid wait timeout");
      const result = await agent.waitForFinish(agentId, timeout, signal);
      if (result.final && result.final.id !== agentId) throw new Error("Unexpected Agent");
      return result;
    },
    async create(input) {
      if ("config" in input) throw new Error("Nested config is unsupported for SDK Agent creation");
      if ("toolPolicy" in input && !ToolPolicySchema.safeParse(input.toolPolicy).success)
        throw new Error("Invalid or unsupported tool policy");
      if (input.outputSchema && !input.initialPrompt?.trim())
        throw new Error("Structured output requires an initial prompt");
      requireId(input.workspaceId);
      const snapshot = await agent.createAgent(input);
      if (snapshot.workspaceId !== input.workspaceId) throw new Error("Unexpected Workspace");
      return snapshot;
    },
    async get(agentId) {
      requireId(agentId);
      const result = await agent.fetchAgent({ agentId });
      if (result && result.agent.id !== agentId) throw new Error("Unexpected Agent");
      return result?.agent ?? null;
    },
  };
  return api;
}
