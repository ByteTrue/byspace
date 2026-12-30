import { describe, expect, it } from "vitest";
import {
  AUTO_ARCHIVE_LABEL,
  CHIEF_MAIN_SESSION_LABEL,
  CHIEF_SESSION_KEY_LABEL,
  PARENT_AGENT_ID_LABEL,
  getChiefSessionKeyFromLabels,
  getOpenAgentTabLabel,
  isChiefMainSession,
  isReservedAgentLabel,
} from "./agent-labels.js";
import {
  AgentProfileSchema,
  MutableDaemonConfigPatchSchema,
  MutableDaemonConfigSchema,
  SessionInboundMessageSchema,
  SessionOutboundMessageSchema,
  resolveAgentProfileTier,
} from "./messages.js";
import { WSOutboundMessageSchema as GeneratedWSOutboundMessageSchema } from "./generated/validation/ws-outbound.aot.js";

describe("chief protocol schemas & labels", () => {
  it("reserves daemon-owned chief labels while keeping client labels editable", () => {
    expect(isReservedAgentLabel("byspace.agent-role")).toBe(false);
    expect(isReservedAgentLabel(AUTO_ARCHIVE_LABEL)).toBe(true);
    expect(isReservedAgentLabel(CHIEF_MAIN_SESSION_LABEL)).toBe(true);
    expect(isReservedAgentLabel(CHIEF_SESSION_KEY_LABEL)).toBe(true);
    expect(isReservedAgentLabel("byspace.schedule-id")).toBe(true);

    expect(isReservedAgentLabel(PARENT_AGENT_ID_LABEL)).toBe(false);
    expect(isReservedAgentLabel(getOpenAgentTabLabel("web-1"))).toBe(false);
    expect(isReservedAgentLabel("team.custom")).toBe(false);

    expect(isChiefMainSession({ labels: { [CHIEF_MAIN_SESSION_LABEL]: "true" } })).toBe(true);
    expect(isChiefMainSession({ labels: {} })).toBe(false);
    expect(getChiefSessionKeyFromLabels({ [CHIEF_SESSION_KEY_LABEL]: "telegram:12345" })).toBe(
      "telegram:12345",
    );
  });

  it("supports explicit AgentProfile.tier with standard fallback", () => {
    const omitted = AgentProfileSchema.parse({
      id: "prof-default",
      name: "Default",
      provider: "claude",
    });
    expect(omitted.tier).toBeUndefined();
    expect(resolveAgentProfileTier(omitted)).toBe("standard");

    const strong = AgentProfileSchema.parse({
      id: "prof-strong",
      name: "Strong",
      provider: "codex",
      tier: "strong",
    });
    expect(strong.tier).toBe("strong");
    expect(resolveAgentProfileTier(strong)).toBe("strong");
  });

  it("parses MutableDaemonConfig.chief defaults and patches", () => {
    const config = MutableDaemonConfigSchema.parse({
      relayEndpoints: [],
      idleRuntimeCleanup: true,
      resumeOnStartup: false,
      resumePrompt: "Resume working.",
      update: {
        autoCheck: true,
        autoDownload: true,
        idleAutoRestart: true,
        checkIntervalMinutes: 360,
      },
      keepAwake: "system",
      startAtLogin: true,
      chief: {
        provider: "pi",
        model: "anthropic/claude-sonnet-4-6",
        thinkingOptionId: "high",
        modeId: "yolo",
        telegram: {
          enabled: true,
          token: "123456:ABCDEF",
          allowFrom: "111,222",
        },
        heartbeat: {},
        dream: {},
      },
    });

    expect(config.chief).toMatchObject({
      provider: "pi",
      model: "anthropic/claude-sonnet-4-6",
      thinkingOptionId: "high",
      modeId: "yolo",
      telegram: {
        enabled: true,
        token: "123456:ABCDEF",
        allowFrom: "111,222",
        groupReplyAll: false,
        showThinking: false,
        showTools: true,
      },
      heartbeat: {
        enabled: false,
        intervalMins: 30,
      },
      dream: {
        enabled: false,
        intervalHours: 6,
      },
    });

    const patch = MutableDaemonConfigPatchSchema.parse({
      chief: {
        provider: "opencode",
        model: "anthropic/claude-opus-4-6",
        telegram: {
          enabled: true,
          showThinking: true,
        },
      },
    });
    expect(patch.chief?.provider).toBe("opencode");
    expect(
      MutableDaemonConfigPatchSchema.safeParse({
        chief: { provider: "chief-opencode" },
      }).success,
    ).toBe(true);
    expect(
      MutableDaemonConfigPatchSchema.safeParse({
        chief: { provider: "" },
      }).success,
    ).toBe(false);
  });

  it("accepts cleared Chief settings without rejecting the daemon lifecycle configuration", () => {
    const message = {
      type: "daemon.config.get.response",
      payload: {
        requestId: "config-after-chief-reset",
        config: {
          relayEndpoints: [],
          idleRuntimeCleanup: true,
          resumeOnStartup: false,
          resumePrompt: "Resume working.",
          update: {
            autoCheck: true,
            autoDownload: true,
            idleAutoRestart: true,
            checkIntervalMinutes: 360,
          },
          keepAwake: "system",
          startAtLogin: true,
          chief: { provider: "pi", workspace: null, providerOptions: null },
        },
      },
    };

    expect(SessionOutboundMessageSchema.safeParse(message).success).toBe(true);
    const parsed = GeneratedWSOutboundMessageSchema.parse({ type: "session", message });
    expect(parsed.message.payload.config).toMatchObject({
      startAtLogin: true,
      update: { autoCheck: true, autoDownload: true, idleAutoRestart: true },
      chief: { workspace: null, providerOptions: null },
    });
  });

  it("validates chief inbound requests and outbound responses through zod-aot", () => {
    const requests = [
      {
        type: "chief.get_status.request",
        requestId: "req-status",
      },
      {
        type: "chief.trigger.request",
        requestId: "req-trigger",
        action: "heartbeat",
      },
    ];

    for (const msg of requests) {
      const parsed = SessionInboundMessageSchema.safeParse(msg);
      expect(parsed.success, `failed for ${msg.type}`).toBe(true);
    }

    const status = {
      workspaceDir: "/home/user/.byspace/chief",
      mainAgentId: "agt_chief_main",
      provider: "pi",
      model: "anthropic/claude-sonnet-4-6",
      thinkingOptionId: "high",
      modeId: "yolo",
      timezone: "Asia/Singapore",
      timezoneMode: "auto",
      telegram: {
        configured: true,
        connected: true,
        botUsername: "my_chief_bot",
        pairingUrl: "https://t.me/my_chief_bot?start=pair_123456",
        allowFrom: "998877",
        defaultChatId: 998877,
        lastError: null,
      },
      heartbeatEnabled: true,
      heartbeatIntervalMins: 30,
      dreamEnabled: true,
      dreamIntervalHours: 6,
      pendingJournalEntries: 2,
      cronJobs: [
        {
          id: "job_1",
          sessionKey: "telegram:998877",
          cronExpr: "0 9 * * *",
          prompt: "Daily summary",
          description: "Morning digest",
          enabled: true,
          mute: false,
          createdAt: "2026-11-30T00:00:00Z",
          lastRun: null,
          lastError: null,
        },
      ],
    };

    const outboundMessages = [
      {
        type: "chief.get_status.response",
        payload: { requestId: "r1", status, error: null },
      },
      {
        type: "chief.trigger.response",
        payload: {
          requestId: "r2",
          accepted: true,
          message: "Heartbeat triggered",
          status,
          error: null,
        },
      },
      {
        type: "chief.status.update",
        payload: { status },
      },
    ];

    for (const message of outboundMessages) {
      expect(
        SessionOutboundMessageSchema.safeParse(message).success,
        `zod parse failed for ${message.type}`,
      ).toBe(true);
      expect(
        GeneratedWSOutboundMessageSchema.safeParse({ type: "session", message }).success,
        `zod-aot parse failed for ${message.type}`,
      ).toBe(true);
    }
  });

  it("validates Chief native inventory and session RPCs", () => {
    const requests = [
      { type: "chief.inventory.list.request", requestId: "inv-1", sessionKey: "telegram:42" },
      { type: "chief.inbox.ack.request", requestId: "ack", batchId: "msg_1" },
      { type: "chief.inbox.list.request", requestId: "mail" },
      { type: "chief.session.list.request", requestId: "list-1", all: true },
      {
        type: "chief.session.manage.request",
        requestId: "manage-1",
        action: "archive",
        target: "7d",
      },
    ];
    for (const request of requests) {
      expect(SessionInboundMessageSchema.safeParse(request).success, request.type).toBe(true);
    }

    const responses = [
      {
        type: "chief.inventory.list.response",
        payload: {
          requestId: "inv-1",
          commands: [
            {
              name: "review",
              description: "Review changes",
              argumentHint: "[files]",
              kind: "skill",
              source: "skill",
              scope: "project",
              path: "/repo/.agents/skills/review",
            },
          ],
          error: null,
        },
      },
      {
        type: "chief.inbox.ack.response",
        payload: { requestId: "ack", batchId: "msg_1", error: null },
      },
      {
        type: "chief.inbox.list.response",
        payload: {
          requestId: "mail",
          items: [
            {
              eventId: "event",
              chiefId: "main",
              agentId: "worker",
              priorDraftWithheld: true,
              kind: "permission",
              turnId: "turn",
              requestId: "approval",
              state: "pending",
              at: "2026-12-03T00:00:00Z",
            },
          ],
          error: null,
        },
      },
      {
        type: "chief.session.list.response",
        payload: {
          requestId: "list-1",
          provider: "pi",
          sessions: [
            {
              id: "session-native",
              providerHandleId: "/tmp/session-native.jsonl",
              agentId: "agt_chief",
              title: "Chief",
              messageCount: 3,
              modifiedAt: "2026-12-03T00:00:00Z",
              active: true,
              main: true,
              archived: false,
            },
          ],
          archivedCount: 0,
          error: null,
        },
      },
      {
        type: "chief.session.manage.response",
        payload: {
          requestId: "manage-1",
          action: "archive",
          sessionKey: "telegram:42",
          sessionId: null,
          count: 2,
          error: null,
        },
      },
    ];
    for (const message of responses) {
      expect(SessionOutboundMessageSchema.safeParse(message).success, message.type).toBe(true);
      expect(
        GeneratedWSOutboundMessageSchema.safeParse({ type: "session", message }).success,
        message.type,
      ).toBe(true);
    }
  });
});
