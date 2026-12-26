import { describe, expect, test } from "vitest";
import { parseServerInfoStatusPayload, ServerInfoStatusPayloadSchema } from "./server-info.js";
import {
  AgentSnapshotPayloadSchema,
  AgentTimelineItemPayloadSchema,
  SessionOutboundMessageSchema,
  WSHelloMessageSchema,
  WorkspaceSetupSnapshotSchema,
  WorkspaceSetupProgressMessageSchema,
  AgentTimelineEntryPayloadSchema,
} from "./messages.js";

test("terminal listings retain optional per-terminal directories", () => {
  const response = {
    type: "list_terminals_response",
    payload: {
      requestId: "terminal-list",
      cwd: "/workspace",
      terminals: [{ id: "terminal", name: "Shell", workspaceId: "workspace" }],
    },
  };
  expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
  const withDirectory = {
    ...response,
    payload: {
      ...response.payload,
      terminals: [{ ...response.payload.terminals[0], cwd: "/workspace/subdirectory" }],
    },
  };
  expect(SessionOutboundMessageSchema.parse(withDirectory)).toEqual(withDirectory);
});

describe("wire schema compatibility", () => {
  test("provider update snapshots carry the resolved restart scope", () => {
    const operation = {
      id: "1",
      status: "succeeded",
      output: "",
      truncated: false,
      message: "",
      startedAt: "",
      finishedAt: "",
      restartScope: "opencode_server",
    };
    const response = {
      type: "provider.installation.get_update.response",
      payload: { requestId: "1", provider: "work", operation, error: null },
    };
    expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
    expect(
      SessionOutboundMessageSchema.safeParse({
        ...response,
        payload: { ...response.payload, operation: { ...operation, restartScope: "unknown" } },
      }).success,
    ).toBe(false);
  });

  test("daemon reload reports structured provider failures", () => {
    const response = {
      type: "daemon.config.reload.response",
      payload: {
        requestId: "reload-1",
        appliedPaths: [],
        restartRequiredPaths: [],
        overrideControlledPaths: [],
        providerConfigError: {
          provider: "broken-acp",
          code: "invalid_provider_config",
          reason: "ACP providers need a configured command",
        },
        chiefProviderError: {
          provider: "unsupported-chief",
          code: "chief_provider_unsupported",
          reason: "it must resolve to pi-rpc or opencode-http",
          mainAgentRetained: true,
        },
      },
    };
    expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
    expect(() =>
      SessionOutboundMessageSchema.parse({
        ...response,
        payload: {
          ...response.payload,
          chiefProviderError: { provider: "unsupported-chief", reason: 42 },
        },
      }),
    ).toThrow();
  });

  test("reload distinguishes provider config errors from Chief retention", () => {
    const payload = {
      requestId: "reload-2",
      appliedPaths: [],
      restartRequiredPaths: [],
      overrideControlledPaths: [],
    };
    const chief = {
      provider: "broken-chief",
      code: "chief_provider_unavailable",
      reason: "unknown base",
    };
    const type = "daemon.config.reload.response";
    expect(
      SessionOutboundMessageSchema.safeParse({
        type,
        payload: { ...payload, chiefProviderError: chief },
      }).success,
    ).toBe(false);
    expect(
      SessionOutboundMessageSchema.safeParse({
        type,
        payload: { ...payload, providerConfigError: chief },
      }).success,
    ).toBe(false);
    const response = {
      type,
      payload: { ...payload, chiefProviderError: { ...chief, mainAgentRetained: false } },
    };
    expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
  });

  test("reload reports malformed Chief settings without inventing a provider id", () => {
    const response = {
      type: "daemon.config.reload.response",
      payload: {
        requestId: "reload-3",
        appliedPaths: [],
        restartRequiredPaths: [],
        overrideControlledPaths: [],
        chiefProviderError: {
          provider: "",
          code: "invalid_chief_config",
          reason: "chief.workspace: must be a string",
          mainAgentRetained: false,
        },
      },
    };
    expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
  });

  test("a minimal hello parses", () => {
    expect(
      WSHelloMessageSchema.parse({
        type: "hello",
        clientId: "connection-1",
        protocolVersion: 1,
      }),
    ).toEqual({
      type: "hello",
      clientId: "connection-1",
      clientType: "browser",
      protocolVersion: 1,
    });
  });

  test("timeline replacement carries no timeline rows", () => {
    expect(
      SessionOutboundMessageSchema.parse({
        type: "agent.timeline.replacement",
        payload: { agentId: "agent-1", epoch: "epoch-2" },
      }),
    ).toEqual({
      type: "agent.timeline.replacement",
      payload: { agentId: "agent-1", epoch: "epoch-2" },
    });
  });

  test("server info keeps display metadata unchanged on the wire and normalizes it on read", () => {
    const input = {
      status: "server_info",
      serverId: "srv_1",
      hostname: "  linux  ",
      version: "  ",
      machineKind: "  laptop  ",
    };
    expect(ServerInfoStatusPayloadSchema.parse(input)).toEqual(input);
    expect(parseServerInfoStatusPayload(input)).toEqual({
      ...input,
      hostname: "linux",
      version: null,
      machineKind: "laptop",
    });
    expect(parseServerInfoStatusPayload({ ...input, serverId: "  " })).toBeNull();
    expect(parseServerInfoStatusPayload({ ...input, permissions: ["unrecognised"] })).toBeNull();
  });

  test("invalid display metadata does not discard server identity or permissions", () => {
    const input = {
      status: "server_info",
      serverId: "srv_1",
      hostname: 42,
      version: false,
      machineKind: { unexpected: true },
      permissions: [],
      features: { webPush: true },
    };
    expect(ServerInfoStatusPayloadSchema.parse(input)).toEqual(input);
    expect(parseServerInfoStatusPayload(input)).toEqual({
      ...input,
      hostname: null,
      version: null,
      machineKind: null,
    });
    expect(parseServerInfoStatusPayload({ ...input, permissions: ["unrecognised"] })).toBeNull();
    expect(parseServerInfoStatusPayload({ ...input, serverId: false })).toBeNull();
  });

  test("server info strips removed version-gate features and keeps runtime-state features", () => {
    const parsed = parseServerInfoStatusPayload({
      status: "server_info",
      serverId: "srv_1",
      features: {
        webPush: true,
        daemonPasswordManagement: true,
        daemonAccounts: true,
        connectedClients: true,
        connectedHosts: true,
        hostMultiplexing: true,
        networkTunnel: true,
        routedNetworkTunnel: true,
        tailscale: true,
        mcpServer: true,
        mcpServerOAuth: true,
        workspaceScriptTunnels: true,
        tunnelProviders: true,
        daemonDiagnostics: true,
      },
    });

    expect(parsed).toEqual({
      status: "server_info",
      serverId: "srv_1",
      hostname: null,
      version: null,
      features: {
        webPush: true,
        daemonPasswordManagement: true,
        daemonAccounts: true,
      },
    });
  });

  test("assistant timeline message ids remain optional", () => {
    expect(
      AgentTimelineItemPayloadSchema.parse({
        type: "assistant_message",
        text: "old daemon shape",
      }),
    ).toEqual({
      type: "assistant_message",
      text: "old daemon shape",
    });
    expect(
      AgentTimelineItemPayloadSchema.parse({
        type: "assistant_message",
        text: "new daemon shape",
        messageId: "msg-1",
      }),
    ).toEqual({
      type: "assistant_message",
      text: "new daemon shape",
      messageId: "msg-1",
    });
  });

  test("task progress fields are optional on the wire", () => {
    expect(
      AgentTimelineItemPayloadSchema.parse({
        type: "todo",
        items: [{ text: "Legacy task", completed: false }],
      }),
    ).toEqual({ type: "todo", items: [{ text: "Legacy task", completed: false }] });
    expect(
      AgentTimelineItemPayloadSchema.parse({
        type: "todo",
        items: [
          {
            id: "task-1",
            text: "Current task",
            activeForm: "Working on current task",
            status: "in_progress",
            completed: false,
          },
        ],
      }),
    ).toEqual({
      type: "todo",
      items: [
        {
          id: "task-1",
          text: "Current task",
          activeForm: "Working on current task",
          status: "in_progress",
          completed: false,
        },
      ],
    });
  });

  test("agent snapshots require rewind capabilities", () => {
    const parsed = AgentSnapshotPayloadSchema.safeParse({
      id: "agent-1",
      provider: "claude",
      cwd: "/tmp/project",
      model: null,
      thinkingOptionId: null,
      effectiveThinkingOptionId: null,
      createdAt: "2026-05-23T00:00:00.000Z",
      updatedAt: "2026-05-23T00:00:00.000Z",
      lastUserMessageAt: null,
      status: "idle",
      capabilities: {
        supportsStreaming: true,
        supportsSessionPersistence: true,
        supportsDynamicModes: true,
        supportsMcpServers: true,
        supportsReasoningStream: true,
        supportsToolInvocations: true,
      },
      currentModeId: null,
      availableModes: [],
      pendingPermissions: [],
      persistence: null,
      title: null,
      labels: {},
    });

    expect(parsed.success).toBe(false);
  });

  test("notification timeline items parse their level and message", () => {
    expect(
      AgentTimelineItemPayloadSchema.parse({
        type: "notification",
        level: "warning",
        message: "Command blocked by user",
      }),
    ).toEqual({
      type: "notification",
      level: "warning",
      message: "Command blocked by user",
    });
  });
});

test("timeline entries accept identity merges", () => {
  const entry = {
    provider: "codex",
    item: { type: "notification", level: "warning", message: "Working" },
    timestamp: "2026-09-07T00:00:00.000Z",
    seqStart: 1,
    seqEnd: 2,
    sourceSeqRanges: [{ startSeq: 1, endSeq: 2 }],
    collapsed: ["identity"],
  };
  expect(AgentTimelineEntryPayloadSchema.parse(entry)).toEqual(entry);
});

test("blocked setup preserves provenance and failure states", () => {
  const snapshot = {
    status: "blocked",
    error: null,
    detail: {
      type: "worktree_setup",
      worktreePath: "/workspace",
      branchName: "fork",
      log: "",
      commands: [],
    },
    blockedSource: {
      kind: "change_request",
      forge: "github",
      number: 42,
      headRepository: "contributor/project",
    },
  };
  expect(WorkspaceSetupSnapshotSchema.parse(snapshot)).toEqual(snapshot);
  const failed = {
    ...snapshot,
    status: "failed",
    error: "Update BySpace to review and run setup.",
  };
  const progress = {
    type: "workspace_setup_progress",
    payload: { ...failed, workspaceId: "workspace" },
  };
  expect(WorkspaceSetupProgressMessageSchema.parse(progress)).toEqual(progress);
  expect(WorkspaceSetupSnapshotSchema.parse(failed)).toEqual(failed);
});
