import { describe, expect, it } from "vitest";
import { i18n } from "@/i18n/i18next";
import { DEFAULT_NOTIFICATION_PREFERENCES } from "@/protocol/notification-preferences";
import type { OsNotificationPayload } from "@/push-notifications/os-notifications";
import { createSessionNotifications, type NotificationSession } from "./session-notifications";

function setup() {
  const sent: OsNotificationPayload[] = [];
  let preferences = structuredClone(DEFAULT_NOTIFICATION_PREFERENCES);
  let session: NotificationSession | undefined;
  let visible = false;
  const notifications = createSessionNotifications({
    serverId: "host",
    getPreferences: () => preferences,
    getSession: () => session,
    isActivelyVisible: () => visible,
    sendNotification: async (notification) => {
      sent.push(notification);
      return true;
    },
  });
  const agent = {
    agentId: "agent",
    reason: "error" as const,
    timestamp: "2026-06-01T12:00:00Z",
    shouldNotify: true,
    notification: {
      title: "Agent failed",
      body: "\u001b[31m**Failed**\u001b[0m\n<script>secret</script>\u202e",
      data: {
        serverId: "host",
        workspaceId: "old-workspace",
        agentId: "agent",
        reason: "error" as const,
        cwd: "/private",
      },
    },
  };
  return {
    sent,
    notifications,
    agent,
    setPreferences: (next: typeof preferences) => {
      preferences = next;
    },
    blur: () => {
      visible = false;
    },
    focus: () => {
      visible = true;
      session = {
        focusedAgentId: "agent",
        focusedTerminalId: "term",
        agents: new Map(),
        pendingPermissions: new Map(),
        agentStreamHead: new Map(),
        agentStreamTail: new Map(),
      };
    },
  };
}

describe("live session notifications", () => {
  it("does not replay an event suppressed while the user was watching", () => {
    const { sent, notifications, agent, focus, blur } = setup();
    focus();
    notifications.agent(agent);
    blur();
    notifications.agent(agent);
    expect(sent).toEqual([]);
  });

  it("honors live preference changes and hides all activity metadata from previews", async () => {
    await i18n.changeLanguage("zh-CN");
    const { sent, notifications, agent, setPreferences } = setup();
    setPreferences({ ...DEFAULT_NOTIFICATION_PREFERENCES, enabled: false });
    notifications.agent(agent);
    expect(sent).toEqual([]);
    setPreferences({ ...DEFAULT_NOTIFICATION_PREFERENCES, hidePreviews: true });
    notifications.agent({ ...agent, timestamp: "2026-06-01T12:01:00Z" });
    expect(sent).toEqual([
      {
        title: "BySpace",
        body: "打开 BySpace 查看更新。",
        data: {
          serverId: "host",
          agentId: "agent",
          workspaceId: "old-workspace",
          reason: "error",
          timestamp: "2026-06-01T12:01:00Z",
        },
      },
    ]);
  });

  it("does not notify a focused agent or terminal and suppresses terminal replays", () => {
    const { sent, notifications, agent, focus } = setup();
    const terminal = {
      serverId: "host",
      terminalId: "term",
      workspaceId: "workspace",
      cwd: "/secret",
      reason: "needs_input" as const,
      timestamp: "2026-06-01T12:00:00Z",
      title: "Secret command",
      body: "Secret output",
      shouldNotify: true,
    };
    notifications.terminal(terminal);
    notifications.terminal(terminal);
    expect(sent).toHaveLength(1);
    expect(sent[0]?.data).toEqual({
      serverId: "host",
      terminalId: "term",
      workspaceId: "workspace",
      reason: "needs_input",
      timestamp: "2026-06-01T12:00:00Z",
    });
    focus();
    notifications.agent(agent);
    notifications.terminal({ ...terminal, timestamp: "2026-06-01T12:01:00Z" });
    expect(sent).toHaveLength(1);
  });

  it("keeps completion events off by default and honors daemon delivery selection", () => {
    const { sent, notifications, agent } = setup();
    notifications.agent({ ...agent, reason: "finished" });
    notifications.agent({ ...agent, shouldNotify: false });
    notifications.terminal({
      terminalId: "term",
      cwd: "/secret",
      reason: "finished",
      timestamp: agent.timestamp,
      title: "Done",
      body: "Output",
      shouldNotify: true,
    });
    expect(sent).toEqual([]);
  });

  it("delivers eligible errors once with sanitized previews and routing-only data", async () => {
    await i18n.changeLanguage("en");
    const { sent, notifications, agent } = setup();
    notifications.agent(agent);
    notifications.agent(agent);
    expect(sent).toEqual([
      {
        title: "Agent needs attention",
        body: "Failed secret",
        data: {
          serverId: "host",
          agentId: "agent",
          workspaceId: "old-workspace",
          reason: "error",
          timestamp: "2026-06-01T12:00:00Z",
        },
      },
    ]);
  });
});
