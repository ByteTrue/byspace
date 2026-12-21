import { i18n } from "@/i18n/i18next";
import {
  buildAgentAttentionNotificationPayload,
  buildNotificationPreview,
  type AgentAttentionNotificationPayload,
  type AgentAttentionReason,
} from "@/protocol/agent-attention-notification";
import {
  shouldDeliverNotification,
  type NotificationEvent,
  type NotificationPreferences,
} from "@/protocol/notification-preferences";
import type { SessionOutboundMessage } from "@/protocol/messages";
import type { SessionState } from "@/stores/session-store";
import type {
  OsNotificationPayload,
  OsNotificationPolicy,
} from "@/push-notifications/os-notifications";

export type NotificationSession = Pick<
  SessionState,
  | "focusedAgentId"
  | "focusedTerminalId"
  | "agents"
  | "pendingPermissions"
  | "agentStreamHead"
  | "agentStreamTail"
>;

interface AgentAttention {
  agentId: string;
  reason: AgentAttentionReason;
  timestamp: string;
  shouldNotify: boolean;
  notification?: AgentAttentionNotificationPayload;
}

type TerminalAttention = Extract<
  SessionOutboundMessage,
  { type: "terminal_attention_required" }
>["payload"];

interface DeliveryCandidate {
  event: NotificationEvent;
  id: string;
  timestamp: string;
  shouldNotify: boolean;
  focused: boolean;
}

interface NotificationPreview {
  event: NotificationEvent;
  preview: string;
  data: Record<string, unknown>;
}

interface SessionNotificationsOptions {
  serverId: string;
  getPreferences: () => NotificationPreferences;
  getSession: () => NotificationSession | undefined;
  isActivelyVisible: () => boolean;
  sendNotification: (
    payload: OsNotificationPayload,
    policy?: OsNotificationPolicy,
  ) => Promise<boolean>;
}

const AGENT_EVENTS: Record<AgentAttentionReason, NotificationEvent> = {
  permission: "agentPermission",
  error: "agentError",
  finished: "agentFinished",
};

interface AgentPreviewInput {
  params: AgentAttention;
  session: NotificationSession | undefined;
  serverId: string;
  workspaceId: string | undefined;
}

function agentPreview({ params, session, serverId, workspaceId }: AgentPreviewInput): string {
  if (params.notification) return params.notification.body;
  if (!session || !workspaceId || params.reason === "error") return "";
  const items = [
    ...(session.agentStreamTail.get(params.agentId) ?? []),
    ...(session.agentStreamHead.get(params.agentId) ?? []),
  ];
  const assistant = items.findLast((item) => item.kind === "assistant_message");
  const permissions = [...session.pendingPermissions.values()];
  const permission = permissions.findLast((pending) => pending.agentId === params.agentId);
  const agentPermissions = session.agents.get(params.agentId)?.pendingPermissions;
  const permissionRequest = permission?.request ?? agentPermissions?.at(-1);
  return buildAgentAttentionNotificationPayload({
    serverId,
    agentId: params.agentId,
    workspaceId,
    reason: params.reason,
    assistantMessage: assistant?.kind === "assistant_message" ? assistant.text : null,
    permissionRequest,
  }).body;
}

// One owner per connected host keeps replays quiet without sharing state across devices.
export function createSessionNotifications(options: SessionNotificationsOptions) {
  const notified = new Map<string, number>();

  function accept(input: DeliveryCandidate): boolean {
    const timestamp = Date.parse(input.timestamp);
    if (!Number.isFinite(timestamp)) return false;
    const key = `${input.event}:${input.id}`;
    const previous = notified.get(key);
    if (previous !== undefined && previous >= timestamp) return false;
    notified.delete(key);
    notified.set(key, timestamp);
    if (notified.size > 512) notified.delete(notified.keys().next().value!);
    return (
      input.shouldNotify &&
      !input.focused &&
      shouldDeliverNotification(options.getPreferences(), input.event)
    );
  }

  function deliver(input: NotificationPreview): void {
    const preferences = options.getPreferences();
    let title = i18n.t(`settings.notifications.content.${input.event}.title`);
    let body =
      buildNotificationPreview(input.preview) ??
      i18n.t(`settings.notifications.content.${input.event}.body`);
    if (preferences.hidePreviews) {
      title = "BySpace";
      body = i18n.t("settings.notifications.content.hidden");
    }
    const locale = i18n.resolvedLanguage === "zh-CN" ? "zh-CN" : "en";
    void options
      .sendNotification({ title, body, data: input.data }, { preferences, locale })
      .catch((error) => console.warn("[Notifications] System notification failed", error));
  }

  return {
    agent(params: AgentAttention): void {
      const session = options.getSession();
      const focused = options.isActivelyVisible() && session?.focusedAgentId === params.agentId;
      const event = AGENT_EVENTS[params.reason];
      if (
        !accept({
          event,
          id: params.agentId,
          timestamp: params.timestamp,
          shouldNotify: params.shouldNotify,
          focused,
        })
      )
        return;
      const workspaceId =
        session?.agents.get(params.agentId)?.workspaceId ?? params.notification?.data.workspaceId;
      const preview = agentPreview({ params, session, serverId: options.serverId, workspaceId });
      deliver({
        event,
        preview,
        data: {
          serverId: options.serverId,
          agentId: params.agentId,
          reason: params.reason,
          timestamp: params.timestamp,
          ...(workspaceId ? { workspaceId } : {}),
        },
      });
    },
    terminal(payload: TerminalAttention): void {
      const focused =
        options.isActivelyVisible() &&
        options.getSession()?.focusedTerminalId === payload.terminalId;
      const event = payload.reason === "needs_input" ? "terminalNeedsInput" : "terminalFinished";
      if (
        !accept({
          event,
          id: payload.terminalId,
          timestamp: payload.timestamp,
          shouldNotify: payload.shouldNotify,
          focused,
        })
      )
        return;
      deliver({
        event,
        preview: payload.body,
        data: {
          serverId: options.serverId,
          terminalId: payload.terminalId,
          reason: payload.reason,
          timestamp: payload.timestamp,
          ...(payload.workspaceId ? { workspaceId: payload.workspaceId } : {}),
        },
      });
    },
  };
}
