import { describe, expect, it } from "vitest";
import {
  AgentSnapshotPayloadSchema,
  BySpaceConfigRawSchema,
  CheckoutGithubCheckDetailsSchema,
  CheckoutPrStatusSchema,
  DirectorySuggestionsResponseSchema,
  FetchWorkspacesResponseMessageSchema,
  ListCommandsResponseSchema,
  ListTerminalsResponseSchema,
  MutableDaemonConfigSchema,
  OpenProjectResponseMessageSchema,
  ProjectRemoveResponseSchema,
  PullRequestTimelineItemSchema,
  PullRequestTimelineResponseSchema,
  SessionOutboundMessageSchema,
  normalizeSessionOutboundMessage,
} from "./messages.js";
import {
  normalizeAgentSlashCommand,
  normalizeBySpaceConfigRaw,
  normalizeCheckoutPrStatus,
  normalizeDirectorySuggestionsResponsePayload,
  normalizeMutableDaemonConfig,
  normalizeProjectDirectoryErrorCode,
  normalizeProjectRemoveResponsePayload,
  normalizePullRequestTimelineResponse,
  normalizeWorkspaceDescriptorPayload,
} from "./normalize.js";
import { TerminalActivitySchema, normalizeTerminalActivity } from "./terminal-activity.js";

describe("wire normalization after validation", () => {
  it("fills workspace container defaults and degrades unknown mergeability", () => {
    const message = SessionOutboundMessageSchema.parse({
      type: "fetch_workspaces_response",
      payload: {
        requestId: "req-workspaces",
        entries: [
          {
            id: "ws-1",
            projectId: "proj-1",
            projectDisplayName: "app",
            projectRootPath: "/repo/app",
            workspaceDirectory: "/repo/app",
            projectKind: "git",
            workspaceKind: "local_checkout",
            name: "app",
            status: "done",
            statusEnteredAt: null,
            activityAt: null,
            gitRuntime: null,
            githubRuntime: {
              pullRequest: {
                url: "https://github.com/acme/app/pull/1",
                title: "Ship",
                state: "OPEN",
                baseRefName: "main",
                headRefName: "feature",
                isMerged: false,
                mergeable: "future-kind",
              },
            },
          },
        ],
        pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
      },
    });

    const normalized = normalizeSessionOutboundMessage(message);
    expect(normalized.type).toBe("fetch_workspaces_response");
    if (normalized.type !== "fetch_workspaces_response") return;
    expect(normalized.payload.emptyProjects).toEqual([]);
    expect(normalized.payload.entries[0]?.scripts).toEqual([]);
    expect(normalized.payload.entries[0]?.githubRuntime?.pullRequest?.mergeable).toBe("UNKNOWN");
  });

  it("preserves absent runtime fields and normalizes mergeability without inventing defaults", () => {
    const base = {
      id: "ws-2",
      projectId: "proj-2",
      projectDisplayName: "app",
      projectRootPath: "/repo/app",
      workspaceDirectory: "/repo/app",
      projectKind: "git" as const,
      workspaceKind: "local_checkout" as const,
      name: "app",
      status: "done" as const,
      statusEnteredAt: null,
      activityAt: null,
      archivingAt: null,
      diffStat: null,
      scripts: [],
      gitRuntime: null,
      githubRuntime: null,
    };
    const parsed = FetchWorkspacesResponseMessageSchema.parse({
      type: "fetch_workspaces_response",
      payload: {
        requestId: "req-workspaces",
        entries: [base],
        pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
      },
    });
    expect(parsed.payload.emptyProjects).toBeUndefined();
    expect(parsed.payload.entries[0]?.githubRuntime).toBeNull();
    const normalized = normalizeWorkspaceDescriptorPayload(parsed.payload.entries[0]!);
    expect(normalized.githubRuntime).toBeNull();
  });

  it("fills agent labels across agent snapshots and status payloads", () => {
    const snapshot = AgentSnapshotPayloadSchema.parse({
      id: "agent-1",
      provider: "mock",
      cwd: "/repo/app",
      model: null,
      createdAt: "2026-01-01T00:00:00.000Z",
      updatedAt: "2026-01-01T00:00:00.000Z",
      lastUserMessageAt: null,
      status: "idle",
      capabilities: {
        supportsStreaming: true,
        supportsSessionPersistence: true,
        supportsDynamicModes: true,
        supportsMcpServers: true,
        supportsReasoningStream: true,
        supportsToolInvocations: true,
        supportsRewindConversation: true,
        supportsRewindFiles: true,
        supportsRewindBoth: true,
      },
      currentModeId: null,
      availableModes: [],
      pendingPermissions: [],
      persistence: null,
      title: null,
    });
    expect(snapshot.labels).toBeUndefined();

    const update = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "agent_update",
        payload: { kind: "upsert", agent: snapshot },
      }),
    );
    expect(update.type).toBe("agent_update");
    if (update.type !== "agent_update" || update.payload.kind !== "upsert") return;
    expect(update.payload.agent.labels).toEqual({});

    const status = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "status",
        payload: {
          status: "agent_created",
          agentId: "agent-1",
          requestId: "req-create",
          agent: snapshot,
        },
      }),
    );
    expect(status.type).toBe("status");
    expect((status.payload as { agent?: { labels?: unknown } }).agent?.labels).toEqual({});
  });

  it("fills daemon config containers while preserving passthrough keys", () => {
    const parsed = MutableDaemonConfigSchema.parse({
      relayEndpoints: [],
      idleRuntimeCleanup: true,
      update: {
        autoCheck: true,
        autoDownload: false,
        idleAutoRestart: false,
        checkIntervalMinutes: 30,
      },
      keepAwake: "off",
      startAtLogin: false,
      futureSetting: { enabled: true },
    });
    expect(parsed.providers).toBeUndefined();
    expect(parsed.metadataGeneration).toBeUndefined();

    const normalized = normalizeMutableDaemonConfig(parsed);
    expect(normalized.providers).toEqual({});
    expect(normalized.metadataGeneration).toEqual({ providers: [] });
    expect((normalized as Record<string, unknown>).futureSetting).toEqual({ enabled: true });

    const response = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "get_daemon_config_response",
        payload: { requestId: "req-config", config: parsed },
      }),
    );
    expect(response.type).toBe("get_daemon_config_response");
    if (response.type !== "get_daemon_config_response") return;
    expect(response.payload.config.providers).toEqual({});
  });

  it("applies checkout PR, check details, and timeline fallbacks outside the schemas", () => {
    const pr = CheckoutPrStatusSchema.parse({
      number: 7,
      url: "https://example.com/pr/7",
      title: "Ship it",
      state: "open",
      baseRefName: "main",
      headRefName: "feature",
      isMerged: false,
      mergeable: "future-kind",
    });
    expect(pr.mergeable).toBe("future-kind");
    expect(pr.checks).toBeUndefined();
    const normalizedPr = normalizeCheckoutPrStatus(pr);
    expect(normalizedPr.mergeable).toBe("UNKNOWN");
    expect(normalizedPr.checks).toEqual([]);

    const details = CheckoutGithubCheckDetailsSchema.parse({
      checkRunId: 1,
      name: "tests",
      pipeline: {
        id: 2,
        status: "success",
        stages: [{ name: "test", status: "success" }],
      },
    });
    expect(details.annotations).toBeUndefined();
    const response = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "checkout.forge.get_check_details.response",
        payload: {
          cwd: "/repo",
          success: true,
          details,
          error: null,
          requestId: "req-details",
        },
      }),
    );
    expect(response.type).toBe("checkout.forge.get_check_details.response");
    if (response.type !== "checkout.forge.get_check_details.response") return;
    expect(response.payload.details?.annotations).toEqual([]);
    expect(response.payload.details?.failedJobs).toEqual([]);
    expect(response.payload.details?.pipeline?.stages[0]?.jobs).toEqual([]);

    const emptyDetails = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "checkout.forge.get_check_details.response",
        payload: { cwd: "/repo", success: false, error: null, requestId: "req-empty" },
      }),
    );
    if (emptyDetails.type !== "checkout.forge.get_check_details.response") return;
    expect(emptyDetails.payload.details).toBeNull();

    const timeline = normalizePullRequestTimelineResponse(
      PullRequestTimelineResponseSchema.parse({
        type: "pull_request_timeline_response",
        payload: {
          items: [{}, { kind: "review" }, { kind: "future-kind", id: "1" }],
          error: { kind: "future-error", message: "x" },
        },
      }),
    );
    expect(timeline.payload.items[0]).toEqual({
      id: "",
      kind: "comment",
      author: "unknown",
      body: "",
      createdAt: 0,
      url: "",
    });
    expect(timeline.payload.items[1]?.kind).toBe("review");
    expect(timeline.payload.items[2]).toMatchObject({ id: "1", kind: "comment" });
    expect(timeline.payload.error).toEqual({ kind: "unknown", message: "x" });

    const missingPayload = normalizePullRequestTimelineResponse(
      PullRequestTimelineResponseSchema.parse({ type: "pull_request_timeline_response" }),
    );
    expect(missingPayload.payload).toEqual({
      cwd: "",
      prNumber: null,
      items: [],
      truncated: false,
      error: null,
      requestId: "",
    });
    expect(PullRequestTimelineItemSchema.safeParse(42).success).toBe(false);
  });

  it("normalizes list commands and terminal activity after structural validation", () => {
    const commands = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "list_commands_response",
        payload: {
          agentId: "agent-1",
          requestId: "req-commands",
          error: null,
          commands: [
            { name: "a", description: "A", argumentHint: "", kind: "skill" },
            { name: "b", description: "B", argumentHint: "", kind: "future" },
            { name: "c", description: "C", argumentHint: "" },
          ],
        },
      }),
    );
    if (commands.type !== "list_commands_response") return;
    expect(commands.payload.commands.map((command) => command.kind)).toEqual([
      "skill",
      "command",
      undefined,
    ]);
    expect(
      normalizeAgentSlashCommand({
        name: "b",
        description: "B",
        argumentHint: "",
        kind: "future",
      }),
    ).toEqual({ name: "b", description: "B", argumentHint: "", kind: "command" });

    const activity = TerminalActivitySchema.parse({
      state: "compacting",
      attentionReason: "future",
      changedAt: 5,
    });
    expect(activity.state).toBe("compacting");
    expect(normalizeTerminalActivity(activity)).toEqual({
      state: "idle",
      attentionReason: null,
      changedAt: 5,
    });

    const terminals = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "list_terminals_response",
        payload: {
          requestId: "req-terminals",
          terminals: [
            {
              id: "terminal-1",
              name: "shell",
              cwd: "/repo",
              activity: { state: "working", attentionReason: null, changedAt: 10 },
            },
          ],
        },
      }),
    );
    if (terminals.type !== "list_terminals_response") return;
    expect(terminals.payload.terminals[0]?.activity).toEqual({
      state: "working",
      attentionReason: null,
      changedAt: 10,
    });
  });

  it("normalizes project, directory, config, and command payload fallbacks", () => {
    const removed = normalizeProjectRemoveResponsePayload(
      ProjectRemoveResponseSchema.parse({
        type: "project.remove.response",
        payload: {
          requestId: "req-remove",
          projectId: "proj-1",
          accepted: true,
          error: null,
        },
      }).payload,
    );
    expect(removed.removedWorkspaceIds).toEqual([]);

    const suggestions = normalizeDirectorySuggestionsResponsePayload({
      directories: ["/repo"],
      error: null,
      requestId: "req-dir",
    });
    expect(suggestions.entries).toEqual([]);

    expect(normalizeProjectDirectoryErrorCode("directory_not_found")).toBe("directory_not_found");
    expect(normalizeProjectDirectoryErrorCode("future")).toBeNull();
    expect(normalizeProjectDirectoryErrorCode(42)).toBeNull();

    const open = normalizeSessionOutboundMessage(
      OpenProjectResponseMessageSchema.parse({
        type: "open_project_response",
        payload: { requestId: "req-open", workspace: null, error: "no", errorCode: "future" },
      }),
    );
    if (open.type !== "open_project_response") return;
    expect(open.payload.errorCode).toBeNull();

    const config = BySpaceConfigRawSchema.parse({
      metadataGeneration: {
        branchName: { instructions: 42, model: "m" },
        commitMessage: "not-an-object",
      },
    });
    const normalizedConfig = normalizeBySpaceConfigRaw(config);
    expect(normalizedConfig.metadataGeneration).toEqual({
      branchName: {},
      commitMessage: {},
    });

    const read = normalizeSessionOutboundMessage(
      SessionOutboundMessageSchema.parse({
        type: "read_project_config_response",
        payload: {
          requestId: "req-read",
          repoRoot: "/repo",
          ok: true,
          config,
          revision: null,
        },
      }),
    );
    if (read.type !== "read_project_config_response" || read.payload.ok === false) return;
    expect(read.payload.config?.metadataGeneration).toEqual({
      branchName: {},
      commitMessage: {},
    });
  });

  it("keeps runtime schema validation structural and rejects malformed containers", () => {
    expect(
      FetchWorkspacesResponseMessageSchema.safeParse({
        type: "fetch_workspaces_response",
        payload: {
          requestId: "req",
          entries: "not-an-array",
          pageInfo: { nextCursor: null, prevCursor: null, hasMore: false },
        },
      }).success,
    ).toBe(false);
    expect(
      CheckoutGithubCheckDetailsSchema.safeParse({
        checkRunId: 1,
        name: "tests",
        annotations: "not-an-array",
      }).success,
    ).toBe(false);
    expect(
      ListCommandsResponseSchema.safeParse({
        type: "list_commands_response",
        payload: { agentId: "a", requestId: "r", error: null, commands: "not-an-array" },
      }).success,
    ).toBe(false);
    expect(
      ProjectRemoveResponseSchema.safeParse({
        type: "project.remove.response",
        payload: { requestId: "r", projectId: "p", accepted: true, error: null },
      }).success,
    ).toBe(true);
    expect(
      DirectorySuggestionsResponseSchema.safeParse({
        type: "directory_suggestions_response",
        payload: { directories: [], error: null, requestId: "r" },
      }).success,
    ).toBe(true);
    expect(
      ListTerminalsResponseSchema.safeParse({
        type: "list_terminals_response",
        payload: {
          requestId: "r",
          terminals: [
            {
              id: "t",
              name: "shell",
              cwd: "/repo",
              activity: { state: 42, changedAt: "not-a-number" },
            },
          ],
        },
      }).success,
    ).toBe(false);
  });
});
