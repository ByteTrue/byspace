import { useRef, useMemo, ReactNode, useCallback, useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useAppActivity } from "@/contexts/use-app-activity";
import { useAppVisible } from "@/hooks/use-app-visible";
import { startPushNotifications } from "@/push-notifications";
import {
  createSetAgentInitializing,
  refreshAgentInitializationTimeout,
} from "@/contexts/use-agent-initialization";
import { deriveAgentStreamTurnLiveness } from "@/timeline/session-stream-reducers";
import {
  consumeForcedTimelineTailReplacement,
  fenceTimelineRequest,
  requestTimelineReplacement,
  TimelineReplacementRequests,
} from "@/timeline/timeline-replacement";
import type { TimelineResponsePayload, ViewedTimelineOwner } from "@/timeline/viewed-timeline-sync";
import type { SessionOutboundMessage } from "@/protocol/messages";
import { parseServerInfoStatusPayload } from "@/protocol/messages";
import { createSessionNotifications } from "@/contexts/session-notifications";
import { APP_SETTINGS_QUERY_KEY, type AppSettings } from "@/hooks/use-settings/storage";
import { DEFAULT_NOTIFICATION_PREFERENCES } from "@/protocol/notification-preferences";

import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { AgentPermissionResponse } from "@/protocol/agent-types";
import { getHostRuntimeStore, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { selectAgentTimelineState, useSessionStore } from "@/stores/session-store";
import { useWorkspaceSetupStore } from "@/stores/workspace-setup-store";
import { sendOsNotification } from "@/push-notifications/os-notifications";
import { getIsAppActivelyVisible, getIsAppVisible } from "@/platform/app-visibility";
import {
  getInitKey,
  getInitDeferred,
  createInitDeferred,
  rejectInitDeferred,
} from "@/utils/agent-initialization";
import { derivePendingPermissionKey } from "@/utils/agent-snapshots";
import { useToast } from "@/contexts/toast-context";
import { toErrorMessage } from "@/lib/error-messages";
import { showProviderNoticeToast } from "@/utils/provider-notice-toast";
import { applyCheckoutStatusUpdateFromEvent } from "@/git/checkout-status-cache";
import { useProviderSubagentStore } from "@/subagents/provider-store";
import { revalidateSessionAfterResume } from "@/contexts/session-resume-revalidation";
import { AppState } from "@/platform/app-state";
import { applyWorktreeCleanupOutcome } from "@/workspace/workspace-archive";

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
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const isConnected = useHostRuntimeIsConnected(serverId);
  const toast = useToast();

  // Zustand store actions
  const setIsPlayingAudio = useSessionStore((state) => state.setIsPlayingAudio);
  const setAgentStreamTail = useSessionStore((state) => state.setAgentStreamTail);
  const setAgentStreamHead = useSessionStore((state) => state.setAgentStreamHead);
  const clearAgentStreamHead = useSessionStore((state) => state.clearAgentStreamHead);
  const setInitializingAgents = useSessionStore((state) => state.setInitializingAgents);
  const bumpHistorySyncGeneration = useSessionStore((state) => state.bumpHistorySyncGeneration);
  const setAgents = useSessionStore((state) => state.setAgents);
  const flushAgentLastActivity = useSessionStore((state) => state.flushAgentLastActivity);
  const setPendingPermissions = useSessionStore((state) => state.setPendingPermissions);
  const updateSessionServerInfo = useSessionStore((state) => state.updateSessionServerInfo);
  const setViewedTimelineSync = useSessionStore((state) => state.setViewedTimelineSync);
  const upsertWorkspaceSetupProgress = useWorkspaceSetupStore((state) => state.upsertProgress);

  // Track focused agent for heartbeat
  const focusedAgentId = useSessionStore(
    (state) => state.sessions[serverId]?.focusedAgentId ?? null,
  );
  const focusedTerminalId = useSessionStore(
    (state) => state.sessions[serverId]?.focusedTerminalId ?? null,
  );
  const _sessionStateTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const appStateRef = useRef(AppState.currentState);
  const forcedTimelineTailReplacements = useRef(new TimelineReplacementRequests());
  const viewedTimelineSyncRef = useRef<ViewedTimelineOwner | null>(null);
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
    viewedTimelineSyncRef.current?.setActive(isAppVisible);
  }, [isAppVisible]);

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
  useEffect(() => startPushNotifications({ connection, serverId }), [connection, serverId]);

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
    const serverInfo = connection.getLastServerInfoMessage();
    if (!serverInfo) {
      return;
    }

    updateSessionServerInfo(serverId, {
      serverId: serverInfo.serverId,
      hostname: serverInfo.hostname,
      version: serverInfo.version,
      ...(serverInfo.machineKind !== undefined ? { machineKind: serverInfo.machineKind } : {}),
      ...(serverInfo.features ? { features: serverInfo.features } : {}),
    });
  }, [connection, serverId, updateSessionServerInfo]);

  // Voice session registration is retired (issue 025 C8).

  // If the connection drops mid-initialization, clear pending flags
  useEffect(() => {
    if (!isConnected) {
      flushAgentLastActivity();
      setInitializingAgents(serverId, new Map());
    }
  }, [flushAgentLastActivity, serverId, isConnected, setInitializingAgents]);

  const applyWorkspaceSetupProgress = useCallback(
    (payload: WorkspaceSetupProgressPayload) => {
      upsertWorkspaceSetupProgress({ serverId, payload });
    },
    [serverId, upsertWorkspaceSetupProgress],
  );

  const applyTimelineResponse = useCallback((receivedPayload: TimelineResponsePayload) => {
    const payload = consumeForcedTimelineTailReplacement(
      receivedPayload,
      forcedTimelineTailReplacements.current,
    );
    if (!payload) return;
    const owner = viewedTimelineSyncRef.current;
    if (!owner) throw new Error("Viewed timeline owner is unavailable");
    owner.applyTimelineResponse(payload);
  }, []);

  useEffect(() => {
    const setAgentInitializing = createSetAgentInitializing(serverId, setInitializingAgents);
    const sync = getHostRuntimeStore().createViewedTimelineOwner(serverId, {
      subscribeConnected: (listener) =>
        connection.subscribeConnectionStatus((state) => listener(state.status === "connected")),
      setSubscription: (agentIds) => connection.setAgentTimelineSubscription(agentIds),
      readCursor: (agentId) => {
        const timeline = selectAgentTimelineState(
          useSessionStore.getState().sessions[serverId],
          agentId,
        );
        return timeline.status === "synced" && timeline.range
          ? { epoch: timeline.range.epoch, endSeq: timeline.range.endSeq }
          : undefined;
      },
      fetchPage: async (agentId, request) => {
        const session = useSessionStore.getState().sessions[serverId];
        const initKey = getInitKey(serverId, agentId);
        const shouldInitialize = selectAgentTimelineState(session, agentId).status !== "synced";
        if (shouldInitialize) {
          if (!getInitDeferred(initKey)) {
            const deferred = createInitDeferred(initKey, request.direction ?? "tail");
            void deferred.promise.catch(() => undefined);
          }
          refreshAgentInitializationTimeout({
            key: initKey,
            agentId,
            setAgentInitializing,
          });
          setAgentInitializing(agentId, true);
        }
        const fencedRequest = fenceTimelineRequest(
          forcedTimelineTailReplacements.current,
          agentId,
          request,
        );
        const requestGeneration = forcedTimelineTailReplacements.current.generation(agentId);
        try {
          const page = await getHostRuntimeStore().fetchAgentTimeline(
            serverId,
            agentId,
            fencedRequest,
          );
          if (forcedTimelineTailReplacements.current.generation(agentId) !== requestGeneration) {
            // The response handler rejected this page. End its catch-up chain too: following
            // hasNewer would register a pre-rewind cursor under the new generation.
            return { ...page, hasNewer: false, endCursor: null };
          }
          if (shouldInitialize && getInitDeferred(initKey)) {
            refreshAgentInitializationTimeout({ key: initKey, agentId, setAgentInitializing });
          }
          return page;
        } catch (error) {
          if (fencedRequest.requestId) {
            forcedTimelineTailReplacements.current.forget(fencedRequest.requestId);
          }
          if (shouldInitialize) {
            setAgentInitializing(agentId, false);
            rejectInitDeferred(initKey, error instanceof Error ? error : new Error(String(error)));
          }
          throw error;
        }
      },
      fetchLatestTail: (agentId) =>
        requestTimelineReplacement(
          {
            fetchAgentTimeline: (requestedAgentId, request) =>
              getHostRuntimeStore().fetchAgentTimeline(serverId, requestedAgentId, request),
          },
          agentId,
          forcedTimelineTailReplacements.current,
        ),
      reportError: (error) => {
        console.warn("[Session] viewed timeline synchronization failed", { serverId, error });
      },
      schedule: (task, delayMs) => {
        const timeout = setTimeout(task, delayMs);
        return () => clearTimeout(timeout);
      },
    });
    viewedTimelineSyncRef.current = sync;
    setViewedTimelineSync(serverId, sync);
    sync.setActive(getIsAppVisible(appStateRef.current));

    return () => {
      if (viewedTimelineSyncRef.current === sync) {
        viewedTimelineSyncRef.current = null;
      }
      setViewedTimelineSync(serverId, null);
      sync.dispose();
    };
  }, [connection, serverId, setInitializingAgents, setViewedTimelineSync]);

  // Daemon message handlers - directly update Zustand store
  useEffect(() => {
    const owner = viewedTimelineSyncRef.current;
    if (!owner) throw new Error("Viewed timeline owner is unavailable");

    const unsubAgentStream = connection.on("agent_stream", (message) => {
      if (message.type !== "agent_stream") return;
      const { agentId, event, timestamp, seq, epoch } = message.payload;
      const parsedTimestamp = new Date(timestamp);
      const streamEvent = event;
      if (
        event.type === "turn_started" ||
        event.type === "turn_completed" ||
        event.type === "turn_failed" ||
        event.type === "turn_canceled"
      ) {
      }
      const turnLiveness = deriveAgentStreamTurnLiveness([
        { event: streamEvent, seq, epoch, timestamp: parsedTimestamp },
      ]);
      if (turnLiveness.length > 0) {
        getHostRuntimeStore().applyAgentTurnLiveness(serverId, agentId, turnLiveness);
      }
      owner.enqueueStreamEvent(agentId, {
        event: streamEvent,
        seq,
        epoch,
        timestamp: parsedTimestamp,
      });

      // NOTE: We don't update lastActivityAt on every stream event to prevent
      // cascading rerenders. The agent_update handler updates agent.lastActivityAt
      // on status changes, which is sufficient for sorting and display purposes.
    });

    const unsubAgentAttention = connection.onAgentAttentionRequired((notification) => {
      notifications.agent(notification);
    });

    const unsubAgentTimeline = connection.on("fetch_agent_timeline_response", (message) => {
      if (message.type !== "fetch_agent_timeline_response") return;
      owner.flushStreamAgent(message.payload.agentId);
      applyTimelineResponse(message.payload);
    });

    const unsubTimelineReplacement = connection.on("agent.timeline.replacement", (message) => {
      if (message.type !== "agent.timeline.replacement") return;
      const agentId = message.payload.agentId;
      owner.flushStreamAgent(agentId);
      // Keep the last good timeline visible until the authoritative replacement arrives. An
      // optimistic clear needs a rollback that can erase newer replacements and live events.
      void requestTimelineReplacement(
        {
          fetchAgentTimeline: (requestedAgentId, request) =>
            getHostRuntimeStore().fetchAgentTimeline(serverId, requestedAgentId, request),
        },
        agentId,
        forcedTimelineTailReplacements.current,
        { destructive: true },
      ).catch((error: unknown) => {
        console.warn("[Session] timeline replacement refresh failed", { serverId, error });
      });
    });

    const unsubProviderSubagentUpdate = connection.on(
      "agent.provider_subagents.update",
      (message) => {
        if (message.type !== "agent.provider_subagents.update") return;
        useProviderSubagentStore.getState().applyUpdate(serverId, message.payload);
      },
    );

    const unsubCheckoutStatusUpdate = connection.on("checkout_status_update", (message) => {
      if (message.type !== "checkout_status_update") return;
      applyCheckoutStatusUpdateFromEvent({ queryClient, serverId, message });
    });

    const unsubWorkspaceSetupProgress = connection.on("workspace_setup_progress", (message) => {
      if (message.type !== "workspace_setup_progress") return;
      applyWorkspaceSetupProgress(message.payload);
    });

    const unsubWorkspaceSetupStatusResponse = connection.on(
      "workspace_setup_status_response",
      (message) => {
        if (message.type !== "workspace_setup_status_response") return;
        const { workspaceId, snapshot } = message.payload;
        if (snapshot) {
          applyWorkspaceSetupProgress({ workspaceId, ...snapshot });
        }
      },
    );

    const unsubWorktreeCleanup = connection.on("workspace.worktree.cleanup", (message) => {
      if (message.type !== "workspace.worktree.cleanup") return;
      const { path, cleanupKey, status } = message.payload;
      applyWorktreeCleanupOutcome({
        serverId,
        cleanupKey,
        status,
        successMessage: t("sidebar.workspace.toasts.archiveDirectoryCleanupSucceeded", { path }),
        failureMessage: t("sidebar.workspace.toasts.archiveDirectoryCleanupFailed", { path }),
        toast,
      });
    });

    const unsubStatus = connection.on("status", (message) => {
      if (message.type !== "status") return;
      const serverInfo = parseServerInfoStatusPayload(message.payload);
      if (serverInfo) {
        updateSessionServerInfo(serverId, {
          serverId: serverInfo.serverId,
          hostname: serverInfo.hostname,
          version: serverInfo.version,
          ...(serverInfo.machineKind !== undefined ? { machineKind: serverInfo.machineKind } : {}),
          ...(serverInfo.features ? { features: serverInfo.features } : {}),
        });
        return;
      }
    });

    const unsubPermissionRequest = connection.on("agent_permission_request", (message) => {
      if (message.type !== "agent_permission_request") return;
      const { agentId, request } = message.payload;

      setPendingPermissions(serverId, (prev) => {
        const next = new Map(prev);
        const key = derivePendingPermissionKey(agentId, request);
        next.set(key, { key, agentId, request });
        return next;
      });
    });

    const unsubPermissionResolved = connection.on("agent_permission_resolved", (message) => {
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

    const unsubTerminalAttention = connection.on("terminal_attention_required", (message) => {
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
      unsubWorktreeCleanup();
      unsubStatus();
      unsubPermissionRequest();
      unsubPermissionResolved();
      unsubTerminalAttention();
    };
  }, [
    connection,
    queryClient,
    serverId,
    setIsPlayingAudio,
    setAgentStreamTail,
    setAgentStreamHead,
    clearAgentStreamHead,
    setInitializingAgents,
    setAgents,
    setPendingPermissions,
    notifications,
    applyWorkspaceSetupProgress,
    applyTimelineResponse,
    updateSessionServerInfo,
    t,
    toast,
  ]);

  const _cancelAgentRun = useCallback(
    (agentId: string) => {
      if (!connection) {
        console.warn("[Session] cancelAgent skipped: daemon unavailable");
        return;
      }
      void connection.cancelAgent(agentId).catch((error) => {
        console.error("[Session] Failed to cancel agent:", error);
      });
    },
    [connection],
  );

  const _deleteAgent = useCallback(
    (agentId: string) => {
      if (!connection) {
        console.warn("[Session] deleteAgent skipped: daemon unavailable");
        return;
      }
      void connection.deleteAgent(agentId).catch((error) => {
        console.error("[Session] Failed to delete agent:", error);
      });
    },
    [connection],
  );

  const _archiveAgent = useCallback(
    (agentId: string) => {
      if (!connection) {
        console.warn("[Session] archiveAgent skipped: daemon unavailable");
        return;
      }
      void connection.archiveAgent(agentId).catch((error) => {
        console.error("[Session] Failed to archive agent:", error);
      });
    },
    [connection],
  );

  const _restartServer = useCallback(
    (reason?: string) => {
      if (!connection) {
        console.warn("[Session] restartServer skipped: daemon unavailable");
        return;
      }
      void connection.restartServer(reason).catch((error) => {
        console.error("[Session] Failed to restart server:", error);
      });
    },
    [connection],
  );

  const _setAgentMode = useCallback(
    (agentId: string, modeId: string) => {
      if (!connection) {
        console.warn("[Session] setAgentMode skipped: daemon unavailable");
        return;
      }
      void connection
        .setAgentMode(agentId, modeId)
        .then((notice) => showProviderNoticeToast(toast, notice))
        .catch((error) => {
          console.error("[Session] Failed to set agent mode:", error);
          toast.error(toErrorMessage(error));
        });
    },
    [connection, toast],
  );

  const _setAgentModel = useCallback(
    (agentId: string, modelId: string | null) => {
      if (!connection) {
        console.warn("[Session] setAgentModel skipped: daemon unavailable");
        return;
      }
      void connection.setAgentModel(agentId, modelId).catch((error) => {
        console.error("[Session] Failed to set agent model:", error);
        toast.error(toErrorMessage(error));
      });
    },
    [connection, toast],
  );

  const _setAgentThinkingOption = useCallback(
    (agentId: string, thinkingOptionId: string | null) => {
      if (!connection) {
        console.warn("[Session] setAgentThinkingOption skipped: daemon unavailable");
        return;
      }
      void connection
        .setAgentThinkingOption(agentId, thinkingOptionId)
        .then((notice) => showProviderNoticeToast(toast, notice))
        .catch((error) => {
          console.error("[Session] Failed to set agent thinking option:", error);
          toast.error(toErrorMessage(error));
        });
    },
    [connection, toast],
  );

  const _respondToPermission = useCallback(
    (agentId: string, requestId: string, response: AgentPermissionResponse) => {
      if (!connection) {
        console.warn("[Session] respondToPermission skipped: daemon unavailable");
        return;
      }
      void connection.respondToPermission(agentId, requestId, response).catch((error) => {
        console.error("[Session] Failed to respond to permission:", error);
      });
    },
    [connection],
  );

  return children;
}
