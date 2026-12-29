import { useRef, useMemo, ReactNode, useCallback, useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useAppActivity } from "@/contexts/use-app-activity";
import { useAppVisible } from "@/hooks/use-app-visible";
import { startPushNotifications } from "@/push-notifications";
import { deriveAgentStreamTurnLiveness } from "@/timeline/session-stream-reducers";
import type { SessionOutboundMessage } from "@/protocol/messages";
import { parseServerInfoStatusPayload } from "@/protocol/server-info";
import { createSessionNotifications } from "@/push-notifications/session-notifications";
import { APP_SETTINGS_QUERY_KEY, type AppSettings } from "@/hooks/use-settings/storage";
import { DEFAULT_NOTIFICATION_PREFERENCES } from "@/protocol/notification-preferences";

import type { DaemonConnection } from "@/daemon/daemon-connection";
import { getHostRuntimeStore, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { type Agent, daemonServerInfoFromPayload, useSessionStore } from "@/stores/session-store";
import { useWorkspaceSetupStore } from "@/stores/workspace-setup-store";
import { isRunningAgentTool } from "@/timeline/viewed-timeline-sync";
import type { StreamItem } from "@/types/stream";
import { buildWorkspaceAgentActivityIndex } from "@/utils/workspace-agent-activity";
import { sendOsNotification } from "@/push-notifications/os-notifications";
import { getIsAppActivelyVisible } from "@/platform/app-visibility";
import { derivePendingPermissionKey } from "@/utils/agent-snapshots";
import { applyCheckoutStatusUpdateFromEvent } from "@/git/checkout-status-cache";
import { useProviderSubagentStore } from "@/subagents/provider-store";
import { revalidateSessionAfterResume } from "@/contexts/session-resume-revalidation";
import { AppState } from "@/platform/app-state";

type WorkspaceSetupProgressPayload = Extract<
  SessionOutboundMessage,
  { type: "workspace_setup_progress" }
>["payload"];

interface SessionProviderSharedProps {
  children?: ReactNode;
  serverId: string;
}

interface SessionProviderConnectionProps extends SessionProviderSharedProps {
  connection: DaemonConnection;
}

export type SessionProviderProps = SessionProviderConnectionProps;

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

function forgetPrompts(serverId: string, connection: DaemonConnection) {
  getHostRuntimeStore().flushAgentStreams(serverId);
  useSessionStore.setState((state) => {
    const session = state.sessions[serverId];
    if (!session || (session.connection && session.connection !== connection)) return state;
    const agents = withoutPromptDetails(session.agents);
    const invalidated = new Set<string>();
    const agentStreamTail = withoutRunningTools(session.agentStreamTail, invalidated);
    const agentStreamHead = withoutRunningTools(session.agentStreamHead, invalidated);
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

function SessionProviderWithConnection({
  children,
  serverId,
  connection,
}: SessionProviderConnectionProps) {
  return (
    <SessionProviderInternal serverId={serverId} connection={connection}>
      {children}
    </SessionProviderInternal>
  );
}

// SessionProvider: Daemon connection message handler that updates Zustand store
export function SessionProvider(props: SessionProviderProps) {
  return <SessionProviderWithConnection {...props} />;
}

function SessionProviderInternal({
  children,
  serverId,
  connection,
}: SessionProviderConnectionProps) {
  const queryClient = useQueryClient();
  const isConnected = useHostRuntimeIsConnected(serverId);

  // Zustand store actions
  const setInitializingAgents = useSessionStore((state) => state.setInitializingAgents);
  const bumpHistorySyncGeneration = useSessionStore((state) => state.bumpHistorySyncGeneration);
  const flushAgentLastActivity = useSessionStore((state) => state.flushAgentLastActivity);
  const setPendingPermissions = useSessionStore((state) => state.setPendingPermissions);
  const updateSessionServerInfo = useSessionStore((state) => state.updateSessionServerInfo);
  const upsertWorkspaceSetupProgress = useWorkspaceSetupStore((state) => state.upsertProgress);

  // Track focused agent for heartbeat
  const focusedAgentId = useSessionStore(
    (state) => state.sessions[serverId]?.focusedAgentId ?? null,
  );
  const focusedTerminalId = useSessionStore(
    (state) => state.sessions[serverId]?.focusedTerminalId ?? null,
  );
  const appStateRef = useRef(AppState.currentState);
  const isAppVisible = useAppVisible();

  useEffect(() => {
    const subscription = AppState.addEventListener("change", (nextState) => {
      appStateRef.current = nextState;
    });

    return () => {
      subscription.remove();
    };
  }, []);

  useEffect(() => {
    getHostRuntimeStore().setViewedTimelineActive(serverId, isAppVisible);
  }, [isAppVisible, serverId]);

  const handleAppResumed = useCallback(
    (awayMs: number) => {
      void revalidateSessionAfterResume({
        awayMs,
        serverId,
        bumpHistorySyncGeneration,
      });
    },
    [bumpHistorySyncGeneration, serverId],
  );

  // App activity tracking (heartbeat, push token registration)
  useAppActivity({
    connection,
    focusedAgentId,
    focusedTerminalId,
    onAppResumed: handleAppResumed,
  });
  useEffect(
    () => startPushNotifications({ connection, serverId, queryClient }),
    [connection, serverId, queryClient],
  );

  const notifications = useMemo(
    () =>
      createSessionNotifications({
        serverId,
        getPreferences: () => {
          const settings = queryClient.getQueryData<AppSettings>(APP_SETTINGS_QUERY_KEY);
          // A cold connection must wait for the persisted device policy.
          return settings?.notifications ?? { ...DEFAULT_NOTIFICATION_PREFERENCES, enabled: false };
        },
        getSession: () => useSessionStore.getState().sessions[serverId],
        isActivelyVisible: () => getIsAppActivelyVisible(appStateRef.current),
        sendNotification: sendOsNotification,
      }),
    [queryClient, serverId],
  );

  useEffect(() => {
    const serverInfo = connection.mcp.getLastServerInfoMessage();
    if (!serverInfo) {
      return;
    }

    updateSessionServerInfo(serverId, daemonServerInfoFromPayload(serverInfo));
  }, [connection, serverId, updateSessionServerInfo]);

  // If the connection drops mid-initialization, clear pending flags
  useEffect(() => {
    if (!isConnected) {
      forgetPrompts(serverId, connection);
      flushAgentLastActivity();
      setInitializingAgents(serverId, new Map());
    }
  }, [connection, flushAgentLastActivity, serverId, isConnected, setInitializingAgents]);

  const applyWorkspaceSetupProgress = useCallback(
    (payload: WorkspaceSetupProgressPayload) => {
      upsertWorkspaceSetupProgress({ serverId, payload });
    },
    [serverId, upsertWorkspaceSetupProgress],
  );

  // Daemon message handlers - directly update Zustand store
  useEffect(() => {
    const runtime = getHostRuntimeStore();

    const unsubAgentStream = connection.host.on("agent_stream", (message) => {
      if (message.type !== "agent_stream") return;
      const { agentId, event, timestamp, seq, epoch } = message.payload;
      const parsedTimestamp = new Date(timestamp);
      const turnLiveness = deriveAgentStreamTurnLiveness([
        { event, seq, epoch, timestamp: parsedTimestamp },
      ]);
      if (turnLiveness.length > 0) {
        runtime.applyAgentTurnLiveness(serverId, agentId, turnLiveness);
      }
      runtime.enqueueAgentStreamEvent(serverId, agentId, {
        event,
        seq,
        epoch,
        timestamp: parsedTimestamp,
      });

      // NOTE: We don't update lastActivityAt on every stream event to prevent
      // cascading rerenders. The agent_update handler updates agent.lastActivityAt
      // on status changes, which is sufficient for sorting and display purposes.
    });

    const unsubAgentAttention = connection.agent.onAgentAttentionRequired((notification) => {
      notifications.agent(notification);
    });

    const unsubAgentTimeline = connection.host.on("agent.timeline.get.response", (message) => {
      if (message.type !== "agent.timeline.get.response") return;
      runtime.flushAgentStream(serverId, message.payload.agentId);
      runtime.applyAgentTimelineResponse(serverId, message.payload);
    });

    const unsubTimelineReplacement = connection.host.on("agent.timeline.replacement", (message) => {
      if (message.type !== "agent.timeline.replacement") return;
      const agentId = message.payload.agentId;
      runtime.flushAgentStream(serverId, agentId);
      // Keep the last good timeline visible until the authoritative replacement arrives. An
      // optimistic clear needs a rollback that can erase newer replacements and live events.
      void runtime
        .requestAgentTimelineReplacement(serverId, agentId, { destructive: true })
        .catch((error: unknown) => {
          console.warn("[Session] timeline replacement refresh failed", { serverId, error });
        });
    });

    const unsubProviderSubagentUpdate = connection.host.on(
      "agent.provider_subagents.update",
      (message) => {
        if (message.type !== "agent.provider_subagents.update") return;
        useProviderSubagentStore.getState().applyUpdate(serverId, message.payload);
      },
    );

    const unsubCheckoutStatusUpdate = connection.host.on("checkout_status_update", (message) => {
      if (message.type !== "checkout_status_update") return;
      applyCheckoutStatusUpdateFromEvent({ queryClient, serverId, message });
    });

    const unsubWorkspaceSetupProgress = connection.host.on(
      "workspace_setup_progress",
      (message) => {
        if (message.type !== "workspace_setup_progress") return;
        applyWorkspaceSetupProgress(message.payload);
      },
    );

    const unsubWorkspaceSetupStatusResponse = connection.host.on(
      "workspace.setup.get_status.response",
      (message) => {
        if (message.type !== "workspace.setup.get_status.response") return;
        const { workspaceId, snapshot } = message.payload;
        if (snapshot) {
          applyWorkspaceSetupProgress({ workspaceId, ...snapshot });
        }
      },
    );

    let hadRead =
      connection.mcp.getLastServerInfoMessage()?.permissions?.includes("workspace.read") ?? false;
    const unsubStatus = connection.host.on("status", (message) => {
      if (message.type !== "status") return;
      const serverInfo = parseServerInfoStatusPayload(message.payload);
      if (serverInfo) {
        const canRead = serverInfo.permissions?.includes("workspace.read") ?? false;
        if (!canRead || serverInfo.scopeChanged || !hadRead) {
          runtime.invalidateAgentAccess(serverId);
          forgetPrompts(serverId, connection);
        }
        if (canRead && (serverInfo.scopeChanged || !hadRead)) {
          void runtime.refreshAgentDirectory({ serverId }).catch(() => {
            /* Keep inaccessible prompts cleared until a fresh directory arrives. */
          });
        }
        hadRead = canRead;
        updateSessionServerInfo(serverId, daemonServerInfoFromPayload(serverInfo));
        return;
      }
    });

    const unsubPermissionRequest = connection.host.on("agent.permission.requested", (message) => {
      if (message.type !== "agent.permission.requested" || !hadRead) return;
      const { agentId, request } = message.payload;

      setPendingPermissions(serverId, (prev) => {
        const next = new Map(prev);
        const key = derivePendingPermissionKey(agentId, request);
        next.set(key, { key, agentId, request });
        return next;
      });
    });

    const unsubPermissionResolved = connection.host.on("agent_permission_resolved", (message) => {
      if (message.type !== "agent_permission_resolved") return;
      const { requestId, agentId } = message.payload;

      setPendingPermissions(serverId, (prev) => {
        const next = new Map(prev);
        const derivedKey = `${agentId}:${requestId}`;
        if (!next.delete(derivedKey)) {
          for (const [key, pending] of next.entries()) {
            if (pending.agentId === agentId && pending.request.id === requestId) {
              next.delete(key);
              break;
            }
          }
        }
        return next;
      });
    });

    const unsubTerminalAttention = connection.host.on("terminal_attention_required", (message) => {
      if (message.type !== "terminal_attention_required") {
        return;
      }
      notifications.terminal(message.payload);
    });

    return () => {
      unsubTimelineReplacement();
      unsubAgentStream();
      unsubAgentTimeline();
      unsubProviderSubagentUpdate();
      unsubAgentAttention();
      unsubCheckoutStatusUpdate();
      unsubWorkspaceSetupProgress();
      unsubWorkspaceSetupStatusResponse();
      unsubStatus();
      unsubPermissionRequest();
      unsubPermissionResolved();
      unsubTerminalAttention();
    };
  }, [
    connection,
    queryClient,
    serverId,
    setPendingPermissions,
    notifications,
    applyWorkspaceSetupProgress,
    updateSessionServerInfo,
  ]);

  return children;
}
