import { z } from "zod";
import { WSOutboundMessageSchema as GeneratedOutboundSchema } from "./generated/validation/ws-outbound.aot.js";
import { describe, expect, test } from "vitest";
import {
  RecentProviderSessionDescriptorPayloadSchema,
  SessionInboundMessageSchema,
  SessionOutboundMessageSchema,
  WSOutboundMessageSchema,
  WorkspaceCreateRequestSchema,
  WorkspaceDescriptorPayloadSchema,
} from "./messages.js";

describe("workspace message schemas", () => {
  test("preserves final directory diagnostics on successful archive", () => {
    const message = {
      type: "workspace.archive.response",
      payload: {
        workspaceId: "ws",
        requestId: "r",
        archivedAt: "2026-01-01T00:00:00Z",
        error: null,
        requiresConfirmation: false,
        directoryLeftBehind: { path: "/repo/a", reason: "locked" },
      },
    };
    expect(SessionOutboundMessageSchema.parse(message)).toEqual(message);
  });
  test("parses workspace archive undo and canceled archive responses", () => {
    const request = {
      type: "workspace.archive.undo.request",
      archiveRequestId: "archive-1",
      workspaceId: "workspace-1",
      requestId: "undo-1",
    };
    const response = {
      type: "workspace.archive.undo.response",
      payload: { workspaceId: "workspace-1", requestId: "undo-1", accepted: true, error: null },
    };
    expect(SessionInboundMessageSchema.parse(request)).toEqual(request);
    expect(SessionOutboundMessageSchema.parse(response)).toEqual(response);
    const canceled = {
      type: "workspace.archive.response",
      payload: {
        workspaceId: "workspace-1",
        requestId: "archive-1",
        archivedAt: null,
        error: null,
        requiresConfirmation: false,
        directoryLeftBehind: null,
        canceled: true,
      },
    };
    expect(SessionOutboundMessageSchema.parse(canceled)).toEqual(canceled);
  });

  test("parses mark-unread request and response", () => {
    expect(
      SessionInboundMessageSchema.parse({
        type: "workspace.mark_unread.request",
        workspaceId: "workspace-1",
        requestId: "req-mark-unread",
      }),
    ).toEqual({
      type: "workspace.mark_unread.request",
      workspaceId: "workspace-1",
      requestId: "req-mark-unread",
    });

    expect(
      SessionOutboundMessageSchema.parse({
        type: "workspace.mark_unread.response",
        payload: {
          requestId: "req-mark-unread",
          workspaceId: "workspace-1",
          markedAgentId: "agent-1",
          success: true,
          error: null,
        },
      }),
    ).toEqual({
      type: "workspace.mark_unread.response",
      payload: {
        requestId: "req-mark-unread",
        workspaceId: "workspace-1",
        markedAgentId: "agent-1",
        success: true,
        error: null,
      },
    });
  });

  test("parses blocked setup status and the explicit setup run RPC", () => {
    expect(
      SessionInboundMessageSchema.parse({
        type: "workspace.setup.run.request",
        workspaceId: "workspace-fork",
        requestId: "run-setup",
      }),
    ).toMatchObject({ type: "workspace.setup.run.request", workspaceId: "workspace-fork" });

    expect(
      SessionOutboundMessageSchema.parse({
        type: "workspace_setup_progress",
        payload: {
          workspaceId: "workspace-fork",
          status: "blocked",
          detail: {
            type: "worktree_setup",
            worktreePath: "/repo/fork",
            branchName: "fork",
            log: "",
            commands: [],
          },
          error: null,
          blockedSource: {
            kind: "change_request",
            forge: "github",
            number: 42,
            headRepository: "contributor/byspace",
          },
        },
      }),
    ).toMatchObject({ payload: { status: "blocked", blockedSource: { number: 42 } } });

    expect(
      SessionOutboundMessageSchema.parse({
        type: "workspace.setup.run.response",
        payload: {
          requestId: "run-setup",
          workspaceId: "workspace-fork",
          started: true,
          error: null,
        },
      }),
    ).toMatchObject({ type: "workspace.setup.run.response", payload: { started: true } });
  });

  test("parses workspace.list.request", () => {
    const parsed = SessionInboundMessageSchema.parse({
      type: "workspace.list.request",
      requestId: "req-1",
      filter: {
        query: "repo",
        projectId: "proj-12",
      },
      sort: [{ key: "activity_at", direction: "desc" }],
      page: { limit: 50 },
      subscribe: {},
    });

    expect(parsed.type).toBe("workspace.list.request");
  });

  test("parses project.add request and response", () => {
    expect(
      SessionInboundMessageSchema.parse({
        type: "project.add.request",
        requestId: "req-add-project",
        cwd: "/repo",
      }),
    ).toEqual({
      type: "project.add.request",
      requestId: "req-add-project",
      cwd: "/repo",
    });

    expect(
      SessionOutboundMessageSchema.parse({
        type: "project.add.response",
        payload: {
          requestId: "req-add-project",
          project: {
            projectId: "/repo",
            projectDisplayName: "repo",
            projectCustomName: null,
            projectRootPath: "/repo",
            projectKind: "git",
          },
          error: null,
        },
      }),
    ).toEqual({
      type: "project.add.response",
      payload: {
        requestId: "req-add-project",
        project: {
          projectId: "/repo",
          projectDisplayName: "repo",
          projectCustomName: null,
          projectRootPath: "/repo",
          projectKind: "git",
        },
        error: null,
      },
    });
  });

  test("accepts subscription objects with valid identifiers", () => {
    for (const request of [
      { type: "agent.list.request", requestId: "req-agents-bool" },
      { type: "workspace.list.request", requestId: "req-workspaces-bool" },
      { type: "workspace.label.list.request", requestId: "req-labels-bool" },
    ]) {
      expect(SessionInboundMessageSchema.safeParse({ ...request, subscribe: true }).success).toBe(
        false,
      );
      expect(
        SessionInboundMessageSchema.safeParse({ ...request, subscribe: { subscriptionId: null } })
          .success,
      ).toBe(false);
    }
    expect(
      SessionInboundMessageSchema.parse({
        type: "agent.list.request",
        requestId: "req-agents-object",
        subscribe: {},
      }),
    ).toMatchObject({ subscribe: {} });
    expect(
      SessionInboundMessageSchema.parse({
        type: "workspace.list.request",
        requestId: "req-workspaces-object",
        subscribe: { subscriptionId: "workspaces-1" },
      }),
    ).toMatchObject({ subscribe: { subscriptionId: "workspaces-1" } });
    expect(
      SessionInboundMessageSchema.parse({
        type: "workspace.label.list.request",
        requestId: "req-labels-object",
        subscribe: { subscriptionId: "labels-1" },
      }),
    ).toMatchObject({ subscribe: { subscriptionId: "labels-1" } });
    for (const subscriptionId of ["", "  "]) {
      expect(
        SessionInboundMessageSchema.safeParse({
          type: "workspace.label.list.request",
          requestId: "req-labels-empty",
          subscribe: { subscriptionId },
        }).success,
      ).toBe(false);
    }
  });

  test("parses active-scoped agent.list.request as an optional extension", () => {
    const legacy = SessionInboundMessageSchema.parse({
      type: "agent.list.request",
      requestId: "req-agents-legacy",
      page: { limit: 50 },
    });
    const activeScoped = SessionInboundMessageSchema.parse({
      type: "agent.list.request",
      requestId: "req-agents-active",
      scope: "active",
      page: { limit: 50 },
      subscribe: {},
    });

    expect(legacy.type).toBe("agent.list.request");
    expect(activeScoped.type).toBe("agent.list.request");
    if (activeScoped.type !== "agent.list.request") {
      throw new Error("Expected agent.list.request");
    }
    expect(activeScoped.scope).toBe("active");
  });

  test("parses optional sequenced directory requests and responses", () => {
    expect(
      SessionInboundMessageSchema.parse({
        type: "project.list.request",
        requestId: "projects-sync",
        sync: { generation: "daemon-generation", afterSeq: 7 },
      }),
    ).toMatchObject({ sync: { generation: "daemon-generation", afterSeq: 7 } });
    expect(
      SessionInboundMessageSchema.parse({
        type: "workspace.list.request",
        requestId: "workspaces-sync",
        sync: { generation: "daemon-generation", afterSeq: 11 },
      }),
    ).toMatchObject({ sync: { generation: "daemon-generation", afterSeq: 11 } });
    expect(
      SessionInboundMessageSchema.parse({
        type: "agent.list.request",
        requestId: "agents-sync",
        scope: "active",
        sync: { generation: "daemon-generation", afterSeq: 13 },
      }),
    ).toMatchObject({ sync: { generation: "daemon-generation", afterSeq: 13 } });

    const response = SessionOutboundMessageSchema.parse({
      type: "project.list.response",
      payload: {
        requestId: "projects-sync",
        projects: [
          {
            projectId: "project-1",
            projectDisplayName: "Project",
            projectRootPath: "/repo",
            projectKind: "git",
            syncSeq: 12,
          },
        ],
        sync: {
          generation: "daemon-generation",
          headSeq: 12,
          mode: "changes",
          removals: [{ id: "project-removed", seq: 10 }],
        },
      },
    });
    expect(response).toMatchObject({
      payload: {
        projects: [{ projectId: "project-1", syncSeq: 12 }],
        sync: { headSeq: 12, removals: [{ id: "project-removed", seq: 10 }] },
      },
    });
  });

  test("parses agent_update without project placement", () => {
    const result = SessionOutboundMessageSchema.safeParse({
      type: "agent_update",
      payload: {
        kind: "upsert",
        agent: {
          id: "agent-1",
          provider: "codex",
          cwd: "/tmp/repo",
          model: null,
          features: [],
          thinkingOptionId: null,
          effectiveThinkingOptionId: null,
          createdAt: "2026-04-04T00:00:00.000Z",
          updatedAt: "2026-04-04T00:00:00.000Z",
          lastUserMessageAt: null,
          status: "running",
          capabilities: {
            supportsStreaming: true,
            supportsSessionPersistence: true,
            supportsDynamicModes: true,
            supportsMcpServers: true,
            supportsReasoningStream: true,
            supportsToolInvocations: true,
            supportsRewindConversation: false,
            supportsRewindFiles: false,
            supportsRewindBoth: false,
          },
          currentModeId: null,
          availableModes: [],
          pendingPermissions: [],
          persistence: null,
          title: null,
          labels: {},
          requiresAttention: false,
          attentionReason: null,
        },
      },
    });

    expect(result.success).toBe(true);
  });

  test("parses paginated agent.history.list.request and response", () => {
    const request = SessionInboundMessageSchema.parse({
      type: "agent.history.list.request",
      requestId: "req-history",
      page: { limit: 25, cursor: "cursor-1" },
      sort: [{ key: "updated_at", direction: "desc" }],
    });
    const response = SessionOutboundMessageSchema.parse({
      type: "agent.history.list.response",
      payload: {
        requestId: "req-history",
        entries: [],
        pageInfo: {
          nextCursor: "cursor-2",
          prevCursor: "cursor-1",
          hasMore: true,
        },
      },
    });

    expect(request.type).toBe("agent.history.list.request");
    expect(response.type).toBe("agent.history.list.response");
  });

  test("parses recent provider session descriptors without legacy handle fields", () => {
    const parsed = RecentProviderSessionDescriptorPayloadSchema.parse({
      providerId: "custom-codex",
      providerLabel: "Custom Codex",
      providerHandleId: "thread-1",
      cwd: "/tmp/repo",
      title: "Resume this",
      firstPromptPreview: "first prompt",
      lastPromptPreview: "last prompt",
      lastActivityAt: "2026-04-30T12:34:56.000Z",
    });

    expect(parsed).toEqual({
      providerId: "custom-codex",
      providerLabel: "Custom Codex",
      providerHandleId: "thread-1",
      cwd: "/tmp/repo",
      title: "Resume this",
      firstPromptPreview: "first prompt",
      lastPromptPreview: "last prompt",
      lastActivityAt: "2026-04-30T12:34:56.000Z",
    });
  });

  test("parses fetch_recent_provider_sessions request and response", () => {
    const request = SessionInboundMessageSchema.parse({
      type: "provider.session.list_recent.request",
      requestId: "req-recent-provider-sessions",
      cwd: "/tmp/repo",
      providers: ["my-claude"],
      since: "2026-04-30T00:00:00.000Z",
      limit: 25,
    });
    const response = SessionOutboundMessageSchema.parse({
      type: "provider.session.list_recent.response",
      payload: {
        requestId: "req-recent-provider-sessions",
        entries: [
          {
            providerId: "my-claude",
            providerLabel: "My Claude",
            providerHandleId: "thread-1",
            cwd: "/tmp/repo",
            title: "Resume this",
            firstPromptPreview: "first prompt",
            lastPromptPreview: "last prompt",
            lastActivityAt: "2026-04-30T12:34:56.000Z",
          },
        ],
      },
    });

    if (request.type !== "provider.session.list_recent.request") {
      throw new Error("expected provider.session.list_recent.request");
    }
    expect(request.providers).toEqual(["my-claude"]);
    expect(request.query).toBeUndefined();
    expect(response.payload).toEqual({
      requestId: "req-recent-provider-sessions",
      entries: [
        {
          providerId: "my-claude",
          providerLabel: "My Claude",
          providerHandleId: "thread-1",
          cwd: "/tmp/repo",
          title: "Resume this",
          firstPromptPreview: "first prompt",
          lastPromptPreview: "last prompt",
          lastActivityAt: "2026-04-30T12:34:56.000Z",
        },
      ],
    });
  });

  test("parses session import search requests and per-provider errors", () => {
    const request = SessionInboundMessageSchema.parse({
      type: "provider.session.list_recent.request",
      requestId: "req-search-provider-sessions",
      query: "invoice",
    });
    const response = SessionOutboundMessageSchema.parse({
      type: "provider.session.list_recent.response",
      payload: {
        requestId: "req-search-provider-sessions",
        entries: [],
        providerErrors: [{ provider: "codex", message: "Codex listing timed out" }],
      },
    });

    if (request.type !== "provider.session.list_recent.request") {
      throw new Error("expected provider.session.list_recent.request");
    }
    expect(request.query).toBe("invoice");
    if (response.type !== "provider.session.list_recent.response") {
      throw new Error("expected provider.session.list_recent.response");
    }
    expect(response.payload.providerErrors).toEqual([
      { provider: "codex", message: "Codex listing timed out" },
    ]);
  });

  test("parses fetch_recent_provider_sessions response with filteredAlreadyImportedCount", () => {
    const response = SessionOutboundMessageSchema.parse({
      type: "provider.session.list_recent.response",
      payload: {
        requestId: "req-recent-provider-sessions",
        entries: [],
        filteredAlreadyImportedCount: 3,
      },
    });

    if (response.type !== "provider.session.list_recent.response") {
      throw new Error("expected provider.session.list_recent.response");
    }
    expect(response.payload.filteredAlreadyImportedCount).toBe(3);
  });

  test("parses new and legacy import agent requests", () => {
    const newRequest = SessionInboundMessageSchema.parse({
      type: "agent.import.request",
      requestId: "req-import-new",
      providerId: "custom-codex",
      providerHandleId: "thread-1",
      cwd: "/tmp/repo",
    });
    const legacyRequest = SessionInboundMessageSchema.parse({
      type: "agent.import.request",
      requestId: "req-import-legacy",
      provider: "custom-codex",
      sessionId: "thread-1",
      cwd: "/tmp/repo",
    });

    expect(newRequest).toEqual({
      type: "agent.import.request",
      requestId: "req-import-new",
      providerId: "custom-codex",
      providerHandleId: "thread-1",
      cwd: "/tmp/repo",
    });
    expect(legacyRequest).toEqual({
      type: "agent.import.request",
      requestId: "req-import-legacy",
      provider: "custom-codex",
      sessionId: "thread-1",
      cwd: "/tmp/repo",
    });
  });

  test("parses project.open.request", () => {
    const parsed = SessionInboundMessageSchema.parse({
      type: "project.open.request",
      cwd: "/tmp/repo",
      requestId: "req-open",
    });

    expect(parsed.type).toBe("project.open.request");
  });

  test("parses a GitHub clone response that registers a project without a workspace", () => {
    const request = SessionInboundMessageSchema.parse({
      type: "project.github.clone.request",
      repo: "a/b",
      cloneProtocol: "https",
      targetDirectory: "~/workspace",
      requestId: "req-clone",
    });
    const response = SessionOutboundMessageSchema.parse({
      type: "project.github.clone.response",
      payload: {
        requestId: "req-clone",
        repo: "a/b",
        checkoutPath: "/tmp/b",
        project: {
          projectId: "project-b",
          projectDisplayName: "b",
          projectRootPath: "/tmp/b",
          projectKind: "git",
        },
        error: null,
      },
    });

    expect(request.type).toBe("project.github.clone.request");
    if (request.type !== "project.github.clone.request") {
      throw new Error("expected project.github.clone.request");
    }
    expect(request.cloneProtocol).toBe("https");
    expect(response.type).toBe("project.github.clone.response");
    if (response.type !== "project.github.clone.response") {
      throw new Error("expected project.github.clone.response");
    }
    expect(response.payload.project?.projectId).toBe("project-b");
  });

  test("rejects invalid project GitHub clone protocols", () => {
    const request = SessionInboundMessageSchema.safeParse({
      type: "project.github.clone.request",
      repo: "a/b",
      cloneProtocol: "ftp",
      targetDirectory: "~/workspace",
      requestId: "req-clone",
    });

    expect(request.success).toBe(false);
  });

  test("rejects project GitHub clone repo paths shorter than owner slash repo", () => {
    const request = SessionInboundMessageSchema.safeParse({
      type: "project.github.clone.request",
      repo: "ab",
      targetDirectory: "~/workspace",
      requestId: "req-clone",
    });
    const response = SessionOutboundMessageSchema.safeParse({
      type: "project.github.clone.response",
      payload: {
        requestId: "req-clone",
        repo: "ab",
        checkoutPath: null,
        project: null,
        error: "failed",
      },
    });

    expect(request.success).toBe(false);
    expect(response.success).toBe(false);
  });

  test("rejects invalid workspace update payload", () => {
    const result = SessionOutboundMessageSchema.safeParse({
      type: "workspace_update",
      payload: {
        kind: "upsert",
        workspace: {
          id: "ws-invalid",
          projectId: "proj-invalid",
          projectDisplayName: "repo",
          projectRootPath: "/repo",
          projectKind: "directory",
          workspaceKind: "local_checkout",
          name: "",
          status: "not-a-bucket",
          activityAt: null,
          scripts: [],
        },
      },
    });

    expect(result.success).toBe(false);
  });

  test("parses workspace descriptors with scripts", () => {
    const parsed = SessionOutboundMessageSchema.parse({
      type: "workspace_update",
      payload: {
        kind: "upsert",
        workspace: {
          id: "ws-1",
          projectId: "proj-1",
          projectDisplayName: "repo",
          projectRootPath: "/repo",
          workspaceDirectory: "/repo",
          projectKind: "directory",
          workspaceKind: "local_checkout",
          name: "repo",
          status: "done",
          statusEnteredAt: null,
          activityAt: null,
          scripts: [
            {
              scriptName: "web",
              port: 3000,
              lifecycle: "running",
              health: "healthy",
            },
          ],
        },
      },
    });

    expect(parsed.type).toBe("workspace_update");
    if (parsed.type !== "workspace_update" || parsed.payload.kind !== "upsert") {
      throw new Error("Expected workspace_update upsert payload");
    }
    expect(parsed.payload.workspace.scripts).toEqual([
      {
        scriptName: "web",
        type: "service",
        port: 3000,
        lifecycle: "running",
        health: "healthy",
        exitCode: null,
        terminalId: null,
      },
    ]);
  });

  test("rejects workspace descriptors without workspaceDirectory", () => {
    const parsed = SessionOutboundMessageSchema.safeParse({
      type: "workspace_update",
      payload: {
        kind: "upsert",
        workspace: {
          id: "workspace",
          projectId: "project",
          projectDisplayName: "repo",
          projectRootPath: "/repo",
          projectKind: "git",
          workspaceKind: "local_checkout",
          name: "repo",
          status: "done",
          statusEnteredAt: null,
          activityAt: null,
          scripts: [],
        },
      },
    });

    expect(parsed.success).toBe(false);
  });

  test("preserves a BySpace-owned worktree slug", () => {
    const parsed = WorkspaceDescriptorPayloadSchema.parse({
      id: "owned-worktree",
      projectId: "project",
      projectDisplayName: "repo",
      projectRootPath: "/repo",
      workspaceDirectory: "/byspace/worktrees/project/feature/packages/app",
      worktreeSlug: "feature",
      projectKind: "git",
      workspaceKind: "worktree",
      name: "feature",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      scripts: [],
    });

    expect(parsed.worktreeSlug).toBe("feature");
  });

  test("defaults omitted workspace archiving state and preserves present timestamps", () => {
    const baseWorkspace = {
      id: "ws-archiving",
      projectId: "proj-archiving",
      projectDisplayName: "repo",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git",
      workspaceKind: "worktree",
      name: "feature",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      scripts: [],
    } as const;
    const archivingAt = "2026-04-30T20:45:00.000Z";

    expect(WorkspaceDescriptorPayloadSchema.parse(baseWorkspace).archivingAt).toBeNull();
    expect(
      WorkspaceDescriptorPayloadSchema.parse({
        ...baseWorkspace,
        archivingAt,
      }).archivingAt,
    ).toBe(archivingAt);
  });

  test("rejects descriptors without statusEnteredAt", () => {
    const baseWorkspace = {
      id: "ws-status-entered",
      projectId: "proj",
      projectDisplayName: "repo",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git",
      workspaceKind: "worktree",
      name: "feature",
      status: "running",
      activityAt: null,
      scripts: [],
    } as const;
    expect(WorkspaceDescriptorPayloadSchema.safeParse(baseWorkspace).success).toBe(false);
  });

  test("preserves statusEnteredAt when present", () => {
    const baseWorkspace = {
      id: "ws-status-entered",
      projectId: "proj",
      projectDisplayName: "repo",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git",
      workspaceKind: "worktree",
      name: "feature",
      status: "running",
      activityAt: null,
      scripts: [],
    } as const;
    const statusEnteredAt = "2026-05-12T10:00:00.000Z";
    expect(
      WorkspaceDescriptorPayloadSchema.parse({
        ...baseWorkspace,
        statusEnteredAt,
      }).statusEnteredAt,
    ).toBe(statusEnteredAt);
  });

  test("preserves explicit statusEnteredAt: null for empty workspaces", () => {
    // The server emits null for workspaces with no contributing agents.
    const baseWorkspace = {
      id: "ws-status-entered",
      projectId: "proj",
      projectDisplayName: "repo",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git",
      workspaceKind: "worktree",
      name: "feature",
      status: "done",
      activityAt: null,
      scripts: [],
    } as const;
    const parsed = WorkspaceDescriptorPayloadSchema.parse({
      ...baseWorkspace,
      statusEnteredAt: null,
    });
    expect(parsed.statusEnteredAt).toBeNull();
  });

  test("parses directory workspace descriptor enum values", () => {
    const parsed = SessionOutboundMessageSchema.parse({
      type: "workspace_update",
      payload: {
        kind: "upsert",
        workspace: {
          id: "directory-workspace",
          projectId: "directory-project",
          projectDisplayName: "repo",
          projectRootPath: "/repo",
          workspaceDirectory: "/repo",
          projectKind: "non_git",
          workspaceKind: "directory",
          name: "repo",
          status: "done",
          statusEnteredAt: null,
          activityAt: null,
          scripts: [],
        },
      },
    });

    expect(parsed.type).toBe("workspace_update");
    if (parsed.type !== "workspace_update" || parsed.payload.kind !== "upsert") {
      throw new Error("Expected workspace_update upsert payload");
    }
    expect(parsed.payload.workspace.projectKind).toBe("non_git");
    expect(parsed.payload.workspace.workspaceKind).toBe("directory");
  });

  test("parses workspace script management request and response payloads", () => {
    expect(
      SessionInboundMessageSchema.parse({
        type: "workspace.script.stop.request",
        requestId: "req-script-stop",
        workspaceId: "ws-repo",
        scriptName: "web",
      }),
    ).toMatchObject({ type: "workspace.script.stop.request", scriptName: "web" });

    expect(
      SessionOutboundMessageSchema.parse({
        type: "workspace.script.start.response",
        payload: {
          requestId: "req-script-start",
          workspaceId: "ws-repo",
          scriptName: "web",
          terminalId: "terminal-1",
          script: {
            scriptName: "web",
            type: "service",
            port: 3000,
            lifecycle: "running",
            health: "healthy",
            terminalId: "terminal-1",
          },
          error: null,
        },
      }),
    ).toMatchObject({
      type: "workspace.script.start.response",
      payload: { script: { terminalId: "terminal-1", lifecycle: "running" } },
    });
  });

  test("parses script_status_update payload", () => {
    const parsed = SessionOutboundMessageSchema.parse({
      type: "script_status_update",
      payload: {
        workspaceId: "ws-repo",
        scripts: [
          {
            scriptName: "web",
            port: null,
            lifecycle: "stopped",
            health: null,
          },
        ],
      },
    });

    if (parsed.type !== "script_status_update") {
      throw new Error("expected script_status_update");
    }
    expect(parsed.payload.workspaceId).toBe("ws-repo");
    expect(parsed.payload.scripts[0]).toMatchObject({
      type: "service",
      exitCode: null,
    });
  });

  test("parses workspace_setup_progress payload", () => {
    const parsed = SessionOutboundMessageSchema.parse({
      type: "workspace_setup_progress",
      payload: {
        workspaceId: "ws-feature-a",
        status: "completed",
        detail: {
          type: "worktree_setup",
          worktreePath: "/repo/.byspace/worktrees/feature-a",
          branchName: "feature-a",
          log: "done",
          commands: [
            {
              index: 1,
              command: "npm install",
              cwd: "/repo/.byspace/worktrees/feature-a",
              log: "done",
              status: "completed",
              exitCode: 0,
              durationMs: 100,
            },
          ],
        },
        error: null,
      },
    });

    expect(parsed.type).toBe("workspace_setup_progress");
  });

  test("parses workspace.setup.get_status.request", () => {
    const parsed = SessionInboundMessageSchema.parse({
      type: "workspace.setup.get_status.request",
      workspaceId: "ws-feature-a",
      requestId: "req-status",
    });

    expect(parsed.type).toBe("workspace.setup.get_status.request");
  });

  test("parses workspace.setup.get_status.response payload", () => {
    const parsed = SessionOutboundMessageSchema.parse({
      type: "workspace.setup.get_status.response",
      payload: {
        requestId: "req-status",
        workspaceId: "ws-feature-a",
        snapshot: {
          status: "completed",
          detail: {
            type: "worktree_setup",
            worktreePath: "/repo/.byspace/worktrees/feature-a",
            branchName: "feature-a",
            log: "done",
            commands: [],
          },
          error: null,
        },
      },
    });

    expect(parsed.type).toBe("workspace.setup.get_status.response");
  });

  test("parses workspace.list.response with optional runtime fields", () => {
    const checks = [
      { name: "legacy", status: "success", url: null },
      {
        name: "deploy",
        status: "pending",
        url: null,
        traits: ["manual", "action_required", "future-forge-trait"],
      },
    ];
    const parsed = SessionOutboundMessageSchema.parse({
      type: "workspace.list.response",
      payload: {
        requestId: "req-workspaces",
        entries: [
          {
            id: "ws-main",
            projectId: "remote:github.com/acme/repo",
            projectDisplayName: "acme/repo",
            projectRootPath: "/tmp/repo",
            workspaceDirectory: "/tmp/repo",
            projectKind: "git",
            workspaceKind: "local_checkout",
            name: "main",
            status: "done",
            statusEnteredAt: null,
            activityAt: null,
            diffStat: {
              additions: 3,
              deletions: 1,
            },
            gitRuntime: {
              currentBranch: "main",
              remoteUrl: "https://github.com/acme/repo.git",
              isBySpaceOwnedWorktree: false,
              isDirty: true,
              aheadBehind: {
                ahead: 2,
                behind: 1,
              },
              aheadOfOrigin: 2,
              behindOfOrigin: 1,
            },
            githubRuntime: {
              featuresEnabled: true,
              pullRequest: {
                url: "https://github.com/acme/repo/pull/123",
                title: "Runtime payloads",
                state: "open",
                baseRefName: "main",
                headRefName: "workspace-git-service",
                isMerged: false,
                checks,
              },
              error: null,
              refreshedAt: "2026-04-12T00:00:00.000Z",
            },
          },
        ],
        pageInfo: {
          nextCursor: null,
          prevCursor: null,
          hasMore: false,
        },
      },
    });

    if (parsed.type !== "workspace.list.response") {
      throw new Error("expected workspace.list.response");
    }
    expect(parsed.payload.entries[0]?.gitRuntime).toMatchObject({
      currentBranch: "main",
      isDirty: true,
      aheadOfOrigin: 2,
    });
    expect(parsed.payload.entries[0]?.githubRuntime?.pullRequest?.title).toBe("Runtime payloads");
    expect(parsed.payload.entries[0]?.githubRuntime?.pullRequest?.checks).toEqual(checks);
  });

  test("older workspace parsers ignore additive runtime fields", () => {
    const message = {
      type: "workspace.list.response",
      payload: {
        requestId: "req-workspaces",
        entries: [
          {
            id: "ws-main",
            projectId: "remote:github.com/acme/repo",
            projectDisplayName: "acme/repo",
            projectRootPath: "/tmp/repo",
            projectKind: "git",
            workspaceKind: "local_checkout",
            name: "main",
            status: "done",
            activityAt: null,
            diffStat: null,
            gitRuntime: {
              currentBranch: "main",
              remoteUrl: "https://github.com/acme/repo.git",
              isBySpaceOwnedWorktree: false,
              isDirty: false,
              aheadBehind: {
                ahead: 0,
                behind: 0,
              },
              aheadOfOrigin: 0,
              behindOfOrigin: 0,
            },
            githubRuntime: {
              featuresEnabled: true,
              pullRequest: null,
              error: null,
              refreshedAt: "2026-04-12T00:00:00.000Z",
            },
          },
        ],
        pageInfo: {
          nextCursor: null,
          prevCursor: null,
          hasMore: false,
        },
      },
    };

    const legacyWorkspaceSchema = z.object({
      id: z.string(),
      projectId: z.string(),
      projectDisplayName: z.string(),
      projectRootPath: z.string(),
      projectKind: z.enum(["git", "non_git"]),
      workspaceKind: z.enum(["local_checkout", "worktree", "directory"]),
      name: z.string(),
      status: z.enum(["needs_input", "failed", "running", "attention", "done"]),
      activityAt: z.string().nullable(),
      diffStat: z
        .object({
          additions: z.number(),
          deletions: z.number(),
        })
        .nullable()
        .optional(),
    });
    const legacyMessageSchema = z.object({
      type: z.literal("workspace.list.response"),
      payload: z.object({
        requestId: z.string(),
        entries: z.array(legacyWorkspaceSchema),
        pageInfo: z.object({
          nextCursor: z.string().nullable(),
          prevCursor: z.string().nullable(),
          hasMore: z.boolean(),
        }),
      }),
    });

    const parsed = legacyMessageSchema.parse(message);

    expect(parsed.payload.entries[0]).toEqual({
      id: "ws-main",
      projectId: "remote:github.com/acme/repo",
      projectDisplayName: "acme/repo",
      projectRootPath: "/tmp/repo",
      projectKind: "git",
      workspaceKind: "local_checkout",
      name: "main",
      status: "done",
      activityAt: null,
      diffStat: null,
    });
  });

  test("directory validators require the recorded checkout root instead of inferring it from cwd", () => {
    const response = (checkoutFields: Record<string, unknown>) => ({
      type: "agent.list.response",
      payload: {
        requestId: "req-1",
        entries: [
          {
            agent: {
              id: "agent-1",
              provider: "codex",
              cwd: "C:\\repo",
              model: null,
              features: [],
              thinkingOptionId: null,
              effectiveThinkingOptionId: null,
              createdAt: "2026-04-04T00:00:00.000Z",
              updatedAt: "2026-04-04T00:00:00.000Z",
              lastUserMessageAt: null,
              status: "running",
              capabilities: {
                supportsStreaming: true,
                supportsSessionPersistence: true,
                supportsDynamicModes: true,
                supportsMcpServers: true,
                supportsReasoningStream: true,
                supportsToolInvocations: true,
                supportsRewindConversation: false,
                supportsRewindFiles: false,
                supportsRewindBoth: false,
              },
              currentModeId: null,
              availableModes: [],
              pendingPermissions: [],
              persistence: null,
              title: "Agent 1",
              labels: {},
              requiresAttention: false,
              attentionReason: null,
            },
            project: {
              projectKey: "remote:github.com/acme/repo",
              projectName: "acme/repo",
              checkout: {
                cwd: "C:\\repo\\pkg",
                isGit: true,
                currentBranch: "main",
                remoteUrl: "https://github.com/acme/repo.git",
                isBySpaceOwnedWorktree: false,
                mainRepoRoot: null,
                ...checkoutFields,
              },
            },
          },
        ],
        pageInfo: {
          nextCursor: null,
          prevCursor: null,
          hasMore: false,
        },
      },
    });

    for (const validator of [WSOutboundMessageSchema, GeneratedOutboundSchema]) {
      const validate = (fields: Record<string, unknown>) =>
        validator.safeParse({ type: "session", message: response(fields) });
      const directory = { isGit: false, worktreeRoot: null, currentBranch: null, remoteUrl: null };
      const owned = { isBySpaceOwnedWorktree: true, worktreeRoot: "C:\\repo" };
      expect(validate(directory).success).toBe(true);
      expect(validate({ ...directory, currentBranch: "main" }).success).toBe(false);
      expect(validate(owned).success).toBe(false);
      expect(validate({ ...owned, mainRepoRoot: "C:\\main" }).success).toBe(true);
      expect(validate({}).success).toBe(false);
      expect(validate({ worktreeRoot: null }).success).toBe(false);
      expect(validate({ worktreeRoot: "C:\\repo" })).toMatchObject({
        success: true,
        data: {
          message: {
            payload: {
              entries: [
                { project: { checkout: { worktreeRoot: "C:\\repo", cwd: "C:\\repo\\pkg" } } },
              ],
            },
          },
        },
      });
    }
  });

  test("workspace summary allows omitted forge and round-trips a present forge", () => {
    const baseWorkspace = {
      id: "ws-forge",
      projectId: "proj",
      projectDisplayName: "repo",
      projectRootPath: "/repo",
      workspaceDirectory: "/repo",
      projectKind: "git",
      workspaceKind: "worktree",
      name: "feature",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      scripts: [],
    } as const;

    // The Gitea family omits the workspace-level brand; presentation applies its default.
    expect(WorkspaceDescriptorPayloadSchema.parse(baseWorkspace).forge).toBeUndefined();

    // A present forge round-trips as an open string, like the PR-status forge.
    expect(
      WorkspaceDescriptorPayloadSchema.parse({ ...baseWorkspace, forge: "gitlab" }).forge,
    ).toBe("gitlab");
  });

  test("workspace.create.request rejects old flat backing shape and accepts new source envelope", () => {
    // Old flat shape with backing enum must be rejected.
    const oldFlat = WorkspaceCreateRequestSchema.safeParse({
      type: "workspace.create.request",
      requestId: "req-old",
      backing: "worktree",
      cwd: "/tmp/repo",
      branch: "feat/my-feature",
    });
    expect(oldFlat.success).toBe(false);

    // New envelope shape with source discriminated union must be accepted.
    const newWorktree = WorkspaceCreateRequestSchema.parse({
      type: "workspace.create.request",
      requestId: "req-worktree",
      source: {
        kind: "worktree",
        cwd: "/tmp/repo",
        action: "checkout",
        refName: "feat/my-feature",
      },
    });
    expect(newWorktree.type).toBe("workspace.create.request");
    expect(newWorktree.source.kind).toBe("worktree");

    const branchOff = WorkspaceCreateRequestSchema.parse({
      type: "workspace.create.request",
      requestId: "req-branch-off",
      source: {
        kind: "worktree",
        cwd: "/tmp/repo",
        action: "branch-off",
        branchName: "feature/auth",
        worktreeSlug: "feature-auth",
      },
    });
    expect(branchOff.source).toEqual({
      kind: "worktree",
      cwd: "/tmp/repo",
      action: "branch-off",
      branchName: "feature/auth",
      worktreeSlug: "feature-auth",
    });

    // Directory source must also be accepted.
    const newDirectory = WorkspaceCreateRequestSchema.parse({
      type: "workspace.create.request",
      requestId: "req-dir",
      source: {
        kind: "directory",
        path: "/tmp/repo",
      },
    });
    expect(newDirectory.type).toBe("workspace.create.request");
    expect(newDirectory.source.kind).toBe("directory");

    expect(
      WorkspaceCreateRequestSchema.parse({
        type: "workspace.create.request",
        requestId: "req-managed",
        source: { kind: "managed_directory" },
      }).source,
    ).toEqual({ kind: "managed_directory" });
    expect(
      WorkspaceCreateRequestSchema.safeParse({
        type: "workspace.create.request",
        requestId: "managed-path",
        source: { kind: "managed_directory", path: "/outside" },
      }).success,
    ).toBe(false);
  });

  test("rejects removed workspace.title.set protocol messages and carries branch guard runtime metadata", () => {
    expect(
      SessionInboundMessageSchema.safeParse({
        type: "workspace.title.set.request",
        workspaceId: "ws-1",
        title: "Custom",
        requestId: "req-title",
      }).success,
    ).toBe(false);

    expect(
      SessionOutboundMessageSchema.safeParse({
        type: "workspace.title.set.response",
        payload: {
          requestId: "req-title",
          workspaceId: "ws-1",
          accepted: true,
          title: "Custom",
          error: null,
        },
      }).success,
    ).toBe(false);

    const parsed = WorkspaceDescriptorPayloadSchema.parse({
      id: "ws-1",
      projectId: "prj-1",
      projectDisplayName: "repo",
      projectRootPath: "/tmp/repo",
      workspaceDirectory: "/tmp/repo",
      projectKind: "git",
      workspaceKind: "worktree",
      name: "feat/branch-only",
      title: "should-be-stripped",
      status: "done",
      statusEnteredAt: null,
      activityAt: null,
      gitRuntime: {
        currentBranch: "feat/branch-only",
        defaultBranch: "main",
        upstreamRef: null,
        isBySpaceOwnedWorktree: true,
        isDirty: false,
      },
    });
    expect(parsed.name).toBe("feat/branch-only");
    expect("title" in parsed).toBe(false);
    expect(parsed.gitRuntime).toMatchObject({
      currentBranch: "feat/branch-only",
      defaultBranch: "main",
      upstreamRef: null,
    });
  });
});
