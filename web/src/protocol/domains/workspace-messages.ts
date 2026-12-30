import { z } from "zod";
import { AgentAttachmentsSchema } from "../agent-attachments.js";
import { ProjectPlacementPayloadSchema } from "../project-placement.js";
import { WorkspaceScriptTunnelSchema } from "../tunnels.js";
import { WORKSPACE_LABEL_COLORS } from "../workspace-labels.js";
import { DirectorySyncMetadataSchema, DirectorySyncRequestSchema } from "./agent-messages.js";
import { WorktreeSetupDetailPayloadSchema } from "./agent-payloads.js";
import { CheckoutErrorSchema } from "./checkout-messages.js";

// The daemon accepts only image bytes chosen or acquired by the client. It must
// never fetch a user-provided URL on the host's network.
export const ProjectIconSourceSchema = z.discriminatedUnion("type", [
  z.object({ type: z.literal("automatic") }),
  z.object({ type: z.literal("upload"), data: z.string() }),
]);

export const ProjectRenameRequestSchema = z.object({
  type: z.literal("project.rename.request"),
  projectId: z.string(),
  // Null or empty string clears the override and reverts to the derived name.
  customName: z.string().nullable(),
  requestId: z.string(),
});

export const ProjectIconSetRequestSchema = z.object({
  type: z.literal("project.icon.set.request"),
  projectId: z.string(),
  source: ProjectIconSourceSchema,
  requestId: z.string(),
});

// Separate RPCs prevent a peer without review support from treating either
// a preview or a revision-bound commit as an unconditional mutation.
const ArchiveImpactSchema = z.object({
  revision: z.string().regex(/^[a-f0-9]{64}$/),
  workspaces: z.array(
    z.object({
      workspaceId: z.string(),
      name: z.string(),
      agents: z.number().int().nonnegative(),
      running: z.number().int().nonnegative(),
      terminals: z.number().int().nonnegative(),
      shared: z.boolean(),
      dirty: z.boolean(),
      dispose: z.boolean(),
    }),
  ),
});

export const ProjectRemoveRequestSchema = z.object({
  type: z.literal("project.remove.request"),
  projectId: z.string(),
  requestId: z.string(),
});

export const WorkspaceMetadataPatchRequestSchema = z
  .object({
    type: z.literal("workspace.metadata.patch.request"),
    workspaceId: z.string().min(1),
    patch: z.record(z.string(), z.unknown()),
    requestId: z.string().min(1),
  })
  .strict();

export const WorkspaceMetadataPatchResponseSchema = z.object({
  type: z.literal("workspace.metadata.patch.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    metadata: z.record(z.string(), z.unknown()).nullable(),
    error: z.string().nullable(),
  }),
});

export const WorkspacePinSetRequestSchema = z.object({
  type: z.literal("workspace.pin.set.request"),
  workspaceId: z.string(),
  pinned: z.boolean(),
  requestId: z.string(),
});

export const WorkspaceLabelColorSchema = z.enum(WORKSPACE_LABEL_COLORS);

export const WorkspaceLabelDefinitionSchema = z.object({
  name: z.string(),
  color: WorkspaceLabelColorSchema,
});

const WorkspaceLabelSyncCursorSchema = z.object({
  generation: z.string(),
  afterSeq: z.number().int().nonnegative(),
});

export const WorkspaceLabelListRequestSchema = z.object({
  type: z.literal("workspace.label.list.request"),
  requestId: z.string(),
  subscribe: z.object({ subscriptionId: z.string().regex(/\S/) }),
  sync: WorkspaceLabelSyncCursorSchema.optional(),
});

export const WorkspaceLabelAssignmentSetRequestSchema = z.object({
  type: z.literal("workspace.label.assignment.set.request"),
  requestId: z.string(),
  workspaceId: z.string(),
  label: WorkspaceLabelDefinitionSchema,
  assigned: z.boolean(),
});

/**
 * Editing a label is one operation. A name and a colour are two fields of one thing, and two
 * RPCs can land half-applied — leaving the catalog in a state the user never asked for and the
 * UI with nothing true to say. Both fields are optional; omitting one leaves it alone.
 */
export const WorkspaceLabelUpdateRequestSchema = z.object({
  type: z.literal("workspace.label.update.request"),
  requestId: z.string(),
  name: z.string(),
  newName: z.string().optional(),
  color: WorkspaceLabelColorSchema.optional(),
});

export const WorkspaceLabelDeleteRequestSchema = z.object({
  type: z.literal("workspace.label.delete.request"),
  requestId: z.string(),
  name: z.string(),
});

export const WorkspaceLabelDeleteInspectRequestSchema = z.object({
  type: z.literal("workspace.label.delete.inspect.request"),
  requestId: z.string(),
  name: z.string(),
});

const WorkspaceArchiveCursorSchema = z.object({
  archivedAt: z.string(),
  workspaceId: z.string().min(1),
});

export const WorkspaceArchiveListRequestSchema = z.object({
  type: z.literal("workspace.archive.list.request"),
  requestId: z.string(),
  limit: z.number().int().positive().max(200),
  query: z.string().optional(),
  workspaceId: z.string().min(1).optional(),
  before: WorkspaceArchiveCursorSchema.optional(),
});

export const WorkspaceArchiveListResponseSchema = z.object({
  type: z.literal("workspace.archive.list.response"),
  payload: z.object({
    requestId: z.string(),
    workspaces: z.array(
      WorkspaceArchiveCursorSchema.extend({
        name: z.string(),
        projectName: z.string(),
        cwd: z.string(),
        branch: z.string().nullable(),
        projectId: z.string().nullable(),
        agents: z.array(
          z.object({ id: z.string(), title: z.string().nullable(), provider: z.string() }),
        ),
        agentCount: z.number().int().nonnegative(),
      }),
    ),
    nextCursor: WorkspaceArchiveCursorSchema.nullable(),
  }),
});

export const WorkspaceRecoveryInspectRequestSchema = z.object({
  type: z.literal("workspace.recovery.inspect.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const WorkspaceRecoveryRestoreRequestSchema = z.object({
  type: z.literal("workspace.recovery.restore.request"),
  expectedAction: z.enum(["restore", "unarchive"]),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const ChangeRequestCheckoutSourceSchema = z.object({
  kind: z.literal("change_request"),
  forge: z.string().optional(),
  number: z.number().int().positive(),
  projectPath: z.string().optional(),
});

export const WorkspaceStateBucketSchema = z.enum([
  "needs_input",
  "failed",
  "running",
  "attention",
  "done",
]);

export const FetchWorkspacesRequestMessageSchema = z.object({
  type: z.literal("workspace.list.request"),
  requestId: z.string(),
  filter: z
    .object({
      query: z.string().optional(),
      projectId: z.string().optional(),
    })
    .optional(),
  sort: z
    .array(
      z.object({
        key: z.enum(["status_priority", "activity_at", "name", "project_id"]),
        direction: z.enum(["asc", "desc"]),
      }),
    )
    .optional(),
  page: z
    .object({
      limit: z.number().int().positive().max(200),
      cursor: z.string().min(1).optional(),
    })
    .optional(),
  subscribe: z
    .object({
      subscriptionId: z.string().optional(),
    })
    .optional(),
  // Optional incremental-sync cursor; absent means a full snapshot.
  sync: DirectorySyncRequestSchema.optional(),
});

// Each provider completion replaces the snapshot until done is true.
export const ProjectDiscoverRequestSchema = z.object({
  type: z.literal("project.discover.request"),
  requestId: z.string(),
});
export const ProjectDiscoverResponseSchema = z.object({
  type: z.literal("project.discover.response"),
  payload: z.object({
    requestId: z.string(),
    suggestions: z.array(
      z.object({
        rootPath: z.string(),
        name: z.string(),
        sessionCount: z.number().int(),
        lastActivityAt: z.string(),
      }),
    ),
    partial: z.boolean(),
    done: z.boolean(),
  }),
});

export const ProjectListRequestMessageSchema = z.object({
  type: z.literal("project.list.request"),
  requestId: z.string(),
  // Optional incremental-sync cursor; absent means a full snapshot.
  sync: DirectorySyncRequestSchema.optional(),
});

export const ProjectRenameResponsePayloadSchema = z.object({
  requestId: z.string(),
  projectId: z.string(),
  accepted: z.boolean(),
  customName: z.string().nullable(),
  error: z.string().nullable(),
});

export const ProjectRenameResponseSchema = z.object({
  type: z.literal("project.rename.response"),
  payload: ProjectRenameResponsePayloadSchema,
});

export const ProjectIconSetResponseSchema = z.object({
  type: z.literal("project.icon.set.response"),
  payload: z.object({
    requestId: z.string(),
    projectId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const ProjectRemoveResponsePayloadSchema = z.object({
  cleanupIncomplete: z.boolean().optional(),
  requestId: z.string(),
  projectId: z.string(),
  accepted: z.boolean(),
  removedWorkspaceIds: z.array(z.string()).optional(),
  error: z.string().nullable(),
});

export const ProjectRemoveResponseSchema = z.object({
  type: z.literal("project.remove.response"),
  payload: ProjectRemoveResponsePayloadSchema,
});

export const WorkspacePinSetResponsePayloadSchema = z.object({
  requestId: z.string(),
  workspaceId: z.string(),
  accepted: z.boolean(),
  pinnedAt: z.string().nullable(),
  error: z.string().nullable(),
});

export const WorkspacePinSetResponseSchema = z.object({
  type: z.literal("workspace.pin.set.response"),
  payload: WorkspacePinSetResponsePayloadSchema,
});

export const WorkspaceRecoveryStateSchema = z.discriminatedUnion("kind", [
  z.object({
    kind: z.literal("recoverable"),
    workspaceId: z.string(),
    workspaceName: z.string(),
    action: z.string(),
    branch: z.string().nullable(),
  }),
  z.object({
    kind: z.literal("unavailable"),
    workspaceId: z.string(),
    reason: z.string(),
    message: z.string(),
    conflictingWorkspaceId: z.string().optional(),
  }),
]);

export const WorkspaceRecoveryInspectResponseSchema = z.object({
  type: z.literal("workspace.recovery.inspect.response"),
  payload: z.object({
    requestId: z.string(),
    state: WorkspaceRecoveryStateSchema,
  }),
});

export const WorkspaceRecoveryRestoreResponseSchema = z.object({
  type: z.literal("workspace.recovery.restore.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
    conflictingWorkspaceId: z.string().optional(),
    actionChanged: z.boolean().optional(),
  }),
});

export const DirectorySuggestionsRequestSchema = z.object({
  type: z.literal("project.directory.suggest.request"),
  query: z.string(),
  cwd: z.string().optional(),
  includeFiles: z.boolean().optional(),
  includeDirectories: z.boolean().optional(),
  matchMode: z.enum(["fuzzy", "suffix"]).optional(),
  limit: z.number().int().min(1).max(100).optional(),
  requestId: z.string(),
});

export const BySpaceWorktreeListRequestSchema = z.object({
  type: z.literal("workspace.worktree.list.request"),
  cwd: z.string().optional(),
  repoRoot: z.string().optional(),
  requestId: z.string(),
});

export const BySpaceWorktreeArchiveRequestSchema = z.object({
  type: z.literal("workspace.worktree.archive.request"),
  force: z.boolean().optional(),
  worktreePath: z.string().optional(),
  repoRoot: z.string().optional(),
  branchName: z.string().optional(),
  // Explicit workspace record to archive. A directory can back multiple workspaces
  // (Model B), so resolving the target by cwd alone picks the wrong record. When
  // present the daemon archives this exact workspace; when absent it falls back to
  // resolving by worktreePath, preferring the worktree-kind record on a cwd tie.
  workspaceId: z.string().optional(),
  // Scope of the archive operation. "workspace" archives a single workspace record.
  // "worktree" archives every active workspace whose cwd resolves to the target
  // directory, then removes the directory if it is BySpace-owned. Defaults to "workspace".
  scope: z.enum(["workspace", "worktree"]).optional().default("workspace"),
  requestId: z.string(),
});

export const FirstAgentContextSchema = z.object({
  prompt: z.string().optional(),
  attachments: AgentAttachmentsSchema.optional(),
});

export const CreateBySpaceWorktreeRequestSchema = z.object({
  type: z.literal("workspace.worktree.create.request"),
  cwd: z.string(),
  projectId: z.string().optional(),
  worktreeSlug: z.string().optional(),
  nameContext: z.string().optional(),
  firstAgentContext: FirstAgentContextSchema.optional(),
  refName: z.string().min(1).optional(),
  action: z.enum(["branch-off", "checkout"]).optional(),
  checkoutSource: ChangeRequestCheckoutSourceSchema.optional(),
  requestId: z.string(),
});

export const WorkspaceSetupStatusRequestSchema = z.object({
  type: z.literal("workspace.setup.get_status.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

const WorkspaceAutomationSourceSchema = z.object({
  kind: z.literal("change_request"),
  forge: z.string(),
  number: z.number().int().positive(),
  headRepository: z.string(),
  checkoutId: z.string().optional(),
});

export const WorkspaceSetupRunRequestSchema = z.object({
  type: z.literal("workspace.setup.run.request"),
  approveSource: WorkspaceAutomationSourceSchema.optional(),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const OpenProjectRequestSchema = z.object({
  type: z.literal("project.open.request"),
  // Path used only for workspace lookup/creation. Use the returned workspace.id for all subsequent references.
  cwd: z.string(),
  requestId: z.string(),
});

// Smallest shorthand repo path is "a/b": owner, slash, repository.
const MIN_REPOSITORY_PATH_LENGTH = 3;

export const ProjectDirectoryListRequestSchema = z.object({
  type: z.literal("project.directory.list.request"),
  path: z.string().min(1),
  requestId: z.string(),
});

export const ProjectAddRequestSchema = z.object({
  type: z.literal("project.add.request"),
  cwd: z.string(),
  requestId: z.string(),
});

export const ProjectCreateDirectoryRequestSchema = z.object({
  type: z.literal("project.create_directory.request"),
  parentPath: z.string(),
  name: z.string(),
  requestId: z.string(),
});

export const GithubRepositorySchema = z.object({
  id: z.string().min(1),
  name: z.string().min(1),
  nameWithOwner: z.string().min(MIN_REPOSITORY_PATH_LENGTH),
  description: z.string().nullable(),
  visibility: z.enum(["public", "private", "internal"]),
  updatedAt: z.string(),
  cloneUrl: z.string().min(MIN_REPOSITORY_PATH_LENGTH),
});

export const WorkspaceGithubSearchRepositoriesRequestSchema = z.object({
  type: z.literal("workspace.github.search_repositories.request"),
  query: z.string(),
  limit: z.number().int().min(1).max(50).optional(),
  requestId: z.string(),
});

export const ProjectGithubCloneProtocolSchema = z.enum(["https", "ssh"]);

export const ProjectGithubCloneRequestSchema = z.object({
  type: z.literal("project.github.clone.request"),
  repo: z.string().trim().min(MIN_REPOSITORY_PATH_LENGTH),
  cloneProtocol: ProjectGithubCloneProtocolSchema.optional(),
  targetDirectory: z.string().trim().min(1),
  requestId: z.string(),
});

export const WorkspaceArchiveUndoRequestSchema = z.object({
  type: z.literal("workspace.archive.undo.request"),
  archiveRequestId: z.string().min(1),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const ArchiveWorkspaceRequestSchema = z.object({
  type: z.literal("workspace.archive.request"),
  force: z.boolean().optional(),
  workspaceId: z.string(),
  requestId: z.string(),
});

// Create a new workspace record (enforcing one active workspace per branch/directory
// per host). Managed directories get a fresh path from the daemon.
export const WorkspaceCreateRequestSchema = z.object({
  type: z.literal("workspace.create.request"),
  requestId: z.string(),
  // Optional structured workspace fields persisted with the new record.
  title: z.string().min(1).optional(),
  metadata: z.record(z.string(), z.unknown()).optional(),
  background: z.boolean().optional(),
  // Optional prompt context for workspace-level branch/tab naming.
  firstAgentContext: FirstAgentContextSchema.optional(),
  source: z.discriminatedUnion("kind", [
    z.object({ kind: z.literal("managed_directory") }).strict(),
    z.object({
      kind: z.literal("directory"),
      // Path of the existing checkout/directory to back the workspace.
      path: z.string(),
      projectId: z.string().optional(),
    }),
    z.object({
      kind: z.literal("worktree"),
      // The project whose repo the worktree is cut from.
      cwd: z.string().optional(),
      projectId: z.string().optional(),
      action: z.enum(["branch-off", "checkout"]).optional(),
      // Target branch for checkout, or base ref for branch-off.
      refName: z.string().min(1).optional(),
      baseBranch: z.string().optional(),
      // New branch name for branch-off. The worktree path may use a different slug.
      branchName: z.string().min(1).optional(),
      checkoutSource: ChangeRequestCheckoutSourceSchema.optional(),
      worktreeSlug: z.string().optional(),
    }),
  ]),
});

export const WorkspaceClearAttentionRequestSchema = z.object({
  type: z.literal("workspace.clear_attention.request"),
  workspaceId: z.union([z.string(), z.array(z.string())]),
  requestId: z.string(),
});

export const WorkspaceMarkUnreadRequestSchema = z.object({
  type: z.literal("workspace.mark_unread.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});

export const WorkspaceScriptLifecycleSchema = z.enum(["running", "stopped"]);

export const WorkspaceScriptHealthSchema = z.enum(["healthy", "unhealthy"]);

export const WorkspaceScriptPayloadSchema = z.object({
  scriptName: z.string(),
  type: z.enum(["script", "service"]).optional().default("service"),
  port: z.number().int().positive().nullable(),
  lifecycle: WorkspaceScriptLifecycleSchema,
  health: WorkspaceScriptHealthSchema.nullable(),
  exitCode: z.number().nullable().optional().default(null),
  terminalId: z.string().nullable().optional().default(null),
  tunnel: WorkspaceScriptTunnelSchema.nullable().optional(),
});

const WorkspaceGitRuntimePayloadSchema = z
  .object({
    currentBranch: z.string().nullable().optional(),
    defaultBranch: z.string().nullable().optional(),
    upstreamRef: z.string().nullable().optional(),
    remoteUrl: z.string().nullable().optional(),
    isBySpaceOwnedWorktree: z.boolean().optional(),
    isDirty: z.boolean().nullable().optional(),
    aheadBehind: z
      .object({
        ahead: z.number(),
        behind: z.number(),
      })
      .nullable()
      .optional(),
    aheadOfOrigin: z.number().nullable().optional(),
    behindOfOrigin: z.number().nullable().optional(),
  })
  .optional()
  .nullable();

export const WorkspaceGitHubRuntimePayloadSchema = z
  .object({
    featuresEnabled: z.boolean().optional(),
    pullRequest: z
      .object({
        number: z.number().optional(),
        url: z.string(),
        title: z.string(),
        state: z.string(),
        baseRefName: z.string(),
        headRefName: z.string(),
        isMerged: z.boolean(),
        isDraft: z.boolean().optional(),
        mergeable: z.unknown().optional(),
        checks: z
          .array(
            z.object({
              name: z.string(),
              status: z.enum(["success", "failure", "pending", "skipped", "cancelled"]),
              url: z.string().nullable(),
              workflow: z.string().optional(),
              duration: z.string().optional(),
              // Open so future forge-neutral refinements remain parse-compatible.
              traits: z.array(z.string()).optional(),
            }),
          )
          .optional(),
        checksStatus: z.enum(["none", "pending", "success", "failure"]).optional(),
        reviewDecision: z.enum(["approved", "changes_requested", "pending"]).nullable().optional(),
        repoOwner: z.string().optional(),
        repoName: z.string().optional(),
        github: z.unknown().optional(),
      })
      .nullable()
      .optional(),
    error: z
      .object({
        message: z.string(),
      })
      .nullable()
      .optional(),
  })
  .optional()
  .nullable();

export const WorkspaceDescriptorPayloadSchema = z.object({
  id: z.string(),
  projectId: z.string(),
  projectDisplayName: z.string(),
  // When the user has renamed a project, projectDisplayName carries the resolved
  // value (customName) and projectCustomName mirrors the raw override so the
  // settings UI can prefill its input and offer a "reset" action.
  projectCustomName: z.string().nullable().optional(),
  // Identifies the project's stored custom icon; null means automatic.
  projectCustomIconRevision: z.string().nullable().optional(),
  projectRootPath: z.string(),
  workspaceDirectory: z.string(),
  // Present only for BySpace-owned worktrees; this is the basename of their root directory.
  worktreeSlug: z.string().optional(),
  projectKind: z.enum(["git", "non_git", "directory"]),
  workspaceKind: z.enum(["directory", "local_checkout", "worktree"]),
  name: z.string(),
  pinnedAt: z.string().nullable().optional(),
  metadata: z.record(z.string(), z.unknown()).optional(),
  labels: z.array(z.string()).optional(),
  archivingAt: z.string().nullable().optional().default(null),
  status: WorkspaceStateBucketSchema,
  statusEnteredAt: z.string().nullable(),
  activityAt: z.string().nullable(),
  diffStat: z
    .object({
      additions: z.number(),
      deletions: z.number(),
    })
    .nullable()
    .optional(),
  scripts: z.array(WorkspaceScriptPayloadSchema).optional(),
  gitRuntime: WorkspaceGitRuntimePayloadSchema,
  // Forge-neutral runtime data; the field name is historical.
  githubRuntime: WorkspaceGitHubRuntimePayloadSchema,
  // The forge brand (github/gitlab/gitea/…); absent defaults to GitHub because the
  // Gitea family omits the top-level brand.
  forge: z.string().optional(),
  project: ProjectPlacementPayloadSchema.optional(),
  // Sequence of this latest directory projection.
  syncSeq: z.number().int().positive().optional(),
});

// A project parent that has zero active workspaces. The sidebar renders the
// project row with a new-workspace child so projects persist after their last
// workspace is archived.
export const WorkspaceProjectDescriptorPayloadSchema = z.object({
  projectId: z.string(),
  projectKey: z.string().optional(),
  projectDisplayName: z.string(),
  projectCustomName: z.string().nullable().optional(),
  projectCustomIconRevision: z.string().nullable().optional(),
  // Fingerprints the effective icon, including automatic discovery and the
  // absence of an icon. Clients may persist icon results against this value.
  projectIconRevision: z.string().optional(),
  projectRootPath: z.string(),
  projectKind: z.enum(["git", "non_git", "directory"]),
  // Sequence of this latest directory projection.
  syncSeq: z.number().int().positive().optional(),
});

export const FetchWorkspacesResponseMessageSchema = z.object({
  type: z.literal("workspace.list.response"),
  payload: z.object({
    requestId: z.string(),
    subscriptionId: z.string().nullable().optional(),
    entries: z.array(WorkspaceDescriptorPayloadSchema),
    // Project parents with no active workspaces. Only populated on the first page (no cursor).
    emptyProjects: z.array(WorkspaceProjectDescriptorPayloadSchema).optional(),
    pageInfo: z.object({
      nextCursor: z.string().nullable(),
      prevCursor: z.string().nullable(),
      hasMore: z.boolean(),
    }),
    sync: DirectorySyncMetadataSchema.optional(),
  }),
});

export const WorkspaceUpdateMessageSchema = z.object({
  type: z.literal("workspace_update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      workspace: WorkspaceDescriptorPayloadSchema,
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
    z.object({
      kind: z.literal("remove"),
      id: z.string(),
      // When archiving this workspace leaves its project with no active
      // workspaces, the daemon includes the project parent so the sidebar keeps
      // rendering it without waiting for a full re-hydration.
      emptyProject: WorkspaceProjectDescriptorPayloadSchema.optional(),
      // Project removal rides the existing workspace update channel.
      removedProjectId: z.string().optional(),
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
  ]),
});

const WorkspaceLabelSyncMetadataSchema = z.object({
  mode: z.enum(["snapshot", "changes"]),
  generation: z.string(),
  headSeq: z.number().int().nonnegative(),
  removals: z.array(z.object({ name: z.string(), seq: z.number().int().positive() })),
});

export const WorkspaceLabelListResponseSchema = z.object({
  type: z.literal("workspace.label.list.response"),
  payload: z.object({
    requestId: z.string(),
    labels: z.array(WorkspaceLabelDefinitionSchema),
    sync: WorkspaceLabelSyncMetadataSchema,
  }),
});

export const WorkspaceLabelUpdateSchema = z.object({
  type: z.literal("workspace.label.update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      label: WorkspaceLabelDefinitionSchema,
      previousName: z.string().optional(),
      generation: z.string(),
      seq: z.number().int().positive(),
    }),
    z.object({
      kind: z.literal("remove"),
      name: z.string(),
      generation: z.string(),
      seq: z.number().int().positive(),
    }),
  ]),
});

export const WorkspaceLabelAssignmentSetResponseSchema = z.object({
  type: z.literal("workspace.label.assignment.set.response"),
  payload: z.object({
    requestId: z.string(),
    label: WorkspaceLabelDefinitionSchema,
    workspaceLabels: z.array(z.string()),
  }),
});

export const WorkspaceLabelUpdateResponseSchema = z.object({
  type: z.literal("workspace.label.update.response"),
  payload: z.object({
    requestId: z.string(),
    label: WorkspaceLabelDefinitionSchema,
    affectedWorkspaceCount: z.number().int().nonnegative(),
  }),
});

export const WorkspaceLabelDeleteResponseSchema = z.object({
  type: z.literal("workspace.label.delete.response"),
  payload: z.object({
    requestId: z.string(),
    affectedWorkspaceCount: z.number().int().nonnegative(),
  }),
});

export const WorkspaceLabelDeleteInspectResponseSchema = z.object({
  type: z.literal("workspace.label.delete.inspect.response"),
  payload: z.object({
    requestId: z.string(),
    affectedWorkspaceCount: z.number().int().nonnegative(),
  }),
});

export const ProjectUpdateMessageSchema = z.object({
  type: z.literal("project.update"),
  payload: z.discriminatedUnion("kind", [
    z.object({
      kind: z.literal("upsert"),
      project: WorkspaceProjectDescriptorPayloadSchema,
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
    z.object({
      kind: z.literal("remove"),
      projectId: z.string(),
      generation: z.string().optional(),
      seq: z.number().int().positive().optional(),
    }),
  ]),
});

export const ProjectListResponseMessageSchema = z.object({
  type: z.literal("project.list.response"),
  payload: z.object({
    requestId: z.string(),
    projects: z.array(WorkspaceProjectDescriptorPayloadSchema),
    sync: DirectorySyncMetadataSchema.optional(),
  }),
});

export const ScriptStatusUpdateMessageSchema = z.object({
  type: z.literal("script_status_update"),
  payload: z.object({
    workspaceId: z.string(),
    scripts: z.array(WorkspaceScriptPayloadSchema),
  }),
});

export const WorkspaceSetupProgressMessageSchema = z.object({
  type: z.literal("workspace_setup_progress"),
  payload: z.object({
    workspaceId: z.string(),
    status: z.enum(["running", "completed", "failed", "blocked"]),
    detail: WorktreeSetupDetailPayloadSchema,
    error: z.string().nullable(),
    blockedSource: WorkspaceAutomationSourceSchema.optional(),
  }),
});

export const WorkspaceSetupSnapshotSchema = z.object({
  status: z.enum(["running", "completed", "failed", "blocked"]),
  detail: WorktreeSetupDetailPayloadSchema,
  error: z.string().nullable(),
  blockedSource: WorkspaceAutomationSourceSchema.optional(),
});

export const WorkspaceSetupRunResponseMessageSchema = z.object({
  type: z.literal("workspace.setup.run.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    started: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const WorkspaceSetupStatusResponseMessageSchema = z.object({
  type: z.literal("workspace.setup.get_status.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    snapshot: WorkspaceSetupSnapshotSchema.nullable(),
  }),
});

export const OpenProjectResponseMessageSchema = z.object({
  type: z.literal("project.open.response"),
  payload: z.object({
    requestId: z.string(),
    workspace: WorkspaceDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    // Unknown codes from newer daemons degrade to null; clients fall back to `error`.
    errorCode: z.unknown().nullish(),
  }),
});

export const ProjectDirectoryListResponseSchema = z.object({
  type: z.literal("project.directory.list.response"),
  payload: z.object({
    path: z.string(),
    directories: z.array(z.string()),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

export const ProjectAddResponseSchema = z.object({
  type: z.literal("project.add.response"),
  payload: z.object({
    requestId: z.string(),
    project: WorkspaceProjectDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    errorCode: z.unknown().nullish(),
  }),
});

export const ProjectCreateDirectoryErrorCodeSchema = z.enum([
  "invalid_name",
  "parent_directory_not_found",
  "directory_exists",
  "permission_denied",
  "registration_failed",
  "filesystem_error",
]);

export const ProjectCreateDirectoryResponseSchema = z.object({
  type: z.literal("project.create_directory.response"),
  payload: z.object({
    requestId: z.string(),
    directoryPath: z.string().nullable(),
    project: WorkspaceProjectDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    // Error codes are open-ended on the wire so older clients can still parse
    // responses after a newer daemon learns another failure reason.
    errorCode: z.string().nullable(),
  }),
});

export const WorkspaceGithubSearchRepositoriesResponseSchema = z.object({
  type: z.literal("workspace.github.search_repositories.response"),
  payload: z.discriminatedUnion("status", [
    z.object({
      status: z.literal("success"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      available: z.literal(true),
      error: z.null(),
    }),
    z.object({
      status: z.literal("unavailable"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      reason: z.literal("gh_missing"),
      available: z.literal(false),
      error: z.string(),
    }),
    z.object({
      status: z.literal("unauthenticated"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      available: z.literal(false),
      error: z.string(),
    }),
    z.object({
      status: z.literal("error"),
      requestId: z.string(),
      repositories: z.array(GithubRepositorySchema),
      available: z.literal(true),
      error: z.string(),
    }),
  ]),
});

export const ProjectGithubCloneResponseSchema = z.object({
  type: z.literal("project.github.clone.response"),
  payload: z.object({
    requestId: z.string(),
    repo: z.string().trim().min(MIN_REPOSITORY_PATH_LENGTH),
    checkoutPath: z.string().nullable(),
    project: WorkspaceProjectDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
  }),
});

const WorkspaceScriptOperationPayloadSchema = z.object({
  requestId: z.string(),
  workspaceId: z.string(),
  scriptName: z.string().optional(),
  script: WorkspaceScriptPayloadSchema.nullable().optional(),
  scripts: z.array(WorkspaceScriptPayloadSchema).optional(),
  error: z.string().nullable(),
});

export const WorkspaceScriptListResponseMessageSchema = z.object({
  type: z.literal("workspace.script.list.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

export const WorkspaceScriptStartResponseMessageSchema = z.object({
  type: z.literal("workspace.script.start.response"),
  payload: WorkspaceScriptOperationPayloadSchema.extend({
    terminalId: z.string().nullable(),
  }),
});

export const WorkspaceScriptStopResponseMessageSchema = z.object({
  type: z.literal("workspace.script.stop.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

export const WorkspaceScriptTunnelOpenResponseSchema = z.object({
  type: z.literal("workspace.script.tunnel.open.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

export const WorkspaceScriptTunnelCloseResponseSchema = z.object({
  type: z.literal("workspace.script.tunnel.close.response"),
  payload: WorkspaceScriptOperationPayloadSchema,
});

const DirectoryLeftBehindSchema = z.object({ path: z.string(), reason: z.string() });

export const WorkspaceArchiveUndoResponseMessageSchema = z.object({
  type: z.literal("workspace.archive.undo.response"),
  payload: z.object({
    workspaceId: z.string(),
    requestId: z.string(),
    accepted: z.boolean(),
    error: z.string().nullable(),
  }),
});

const WorkspaceArchiveResultSchema = z.object({
  cleanupIncomplete: z.boolean().optional(),
  requestId: z.string(),
  workspaceId: z.string(),
  archivedAt: z.string().nullable(),
  error: z.string().nullable(),
  requiresConfirmation: z.boolean(),
  canceled: z.boolean().optional(),
  directoryLeftBehind: DirectoryLeftBehindSchema.nullable(),
});
export const ArchiveWorkspaceResponseMessageSchema = z.object({
  type: z.literal("workspace.archive.response"),
  payload: WorkspaceArchiveResultSchema,
});

export const WorkspaceBaseGetRequestSchema = z.object({
  type: z.literal("workspace.base.get.request"),
  workspaceId: z.string(),
  requestId: z.string(),
  includeRefs: z.boolean(),
});
export const WorkspaceBaseGetResponseSchema = z.object({
  type: z.literal("workspace.base.get.response"),
  payload: z.object({
    requestId: z.string(),
    baseRef: z.string().optional(),
    baseRefName: z.string().optional(),
    refs: z.array(z.string()).optional(),
    error: z.string().nullable(),
  }),
});
export const WorkspaceBaseSetRequestSchema = z.object({
  type: z.literal("workspace.base.set.request"),
  workspaceId: z.string(),
  requestId: z.string(),
  baseRef: z.string(),
});
export const WorkspaceBaseSetResponseSchema = z.object({
  type: z.literal("workspace.base.set.response"),
  payload: z.object({
    requestId: z.string(),
    baseRef: z.string().optional(),
    baseRefName: z.string().optional(),

    error: z.string().nullable(),
  }),
});

const ArchivePreviewPayloadSchema = z.object({
  requestId: z.string(),
  impact: ArchiveImpactSchema.optional(),
  error: z.string().nullable(),
});
export const WorkspaceArchivePreviewRequestSchema = z.object({
  type: z.literal("workspace.archive.preview.request"),
  workspaceId: z.string(),
  requestId: z.string(),
});
export const WorkspaceArchivePreviewResponseSchema = z.object({
  type: z.literal("workspace.archive.preview.response"),
  payload: ArchivePreviewPayloadSchema,
});
export const WorkspaceArchiveCommitRequestSchema = z.object({
  type: z.literal("workspace.archive.commit.request"),
  workspaceId: z.string(),
  requestId: z.string(),
  review: z.string().regex(/^[a-f0-9]{64}$/),
  force: z.boolean().optional(),
});
export const WorkspaceArchiveCommitResponseSchema = z.object({
  type: z.literal("workspace.archive.commit.response"),
  payload: WorkspaceArchiveResultSchema,
});
export const ProjectRemovePreviewRequestSchema = z.object({
  type: z.literal("project.remove.preview.request"),
  projectId: z.string(),
  requestId: z.string(),
});
export const ProjectRemovePreviewResponseSchema = z.object({
  type: z.literal("project.remove.preview.response"),
  payload: ArchivePreviewPayloadSchema,
});
export const ProjectRemoveCommitRequestSchema = z.object({
  type: z.literal("project.remove.commit.request"),
  projectId: z.string(),
  requestId: z.string(),
  review: z.string().regex(/^[a-f0-9]{64}$/),
});
export const ProjectRemoveCommitResponseSchema = z.object({
  type: z.literal("project.remove.commit.response"),
  payload: ProjectRemoveResponsePayloadSchema,
});

export const WorkspaceCreateResponseSchema = z.object({
  type: z.literal("workspace.create.response"),
  payload: z.object({
    workspace: WorkspaceDescriptorPayloadSchema.nullable(),
    setupTerminalId: z.string().nullable(),
    setupSkippedReason: z.string().optional(),
    error: z.string().nullable(),
    errorCode: z.string().optional(),
    existingWorkspaceId: z.string().optional(),
    requestId: z.string(),
  }),
});

export const WorkspaceClearAttentionResponseSchema = z.object({
  type: z.literal("workspace.clear_attention.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.union([z.string(), z.array(z.string())]),
    clearedAgentIds: z.array(z.string()),
    results: z.array(
      z.object({
        workspaceId: z.string(),
        clearedAgentIds: z.array(z.string()),
        success: z.boolean(),
        error: z.string().nullable(),
      }),
    ),
    success: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const WorkspaceMarkUnreadResponseSchema = z.object({
  type: z.literal("workspace.mark_unread.response"),
  payload: z.object({
    requestId: z.string(),
    workspaceId: z.string(),
    markedAgentId: z.string().nullable(),
    success: z.boolean(),
    error: z.string().nullable(),
  }),
});

export const DirectorySuggestionsResponseSchema = z.object({
  type: z.literal("project.directory.suggest.response"),
  payload: z.object({
    directories: z.array(z.string()),
    entries: z
      .array(
        z.object({
          path: z.string(),
          kind: z.enum(["file", "directory"]),
        }),
      )
      .optional(),
    error: z.string().nullable(),
    requestId: z.string(),
  }),
});

const BySpaceWorktreeSchema = z.object({
  worktreePath: z.string(),
  createdAt: z.string(),
  branchName: z.string().nullable().optional(),
  head: z.string().nullable().optional(),
});

export const BySpaceWorktreeListResponseSchema = z.object({
  type: z.literal("workspace.worktree.list.response"),
  payload: z.object({
    worktrees: z.array(BySpaceWorktreeSchema),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const BySpaceWorktreeArchiveResponseSchema = z.object({
  type: z.literal("workspace.worktree.archive.response"),
  payload: z.object({
    success: z.boolean(),
    removedAgents: z.array(z.string()).optional(),
    directoryLeftBehind: DirectoryLeftBehindSchema.nullable(),
    error: CheckoutErrorSchema.nullable(),
    requestId: z.string(),
  }),
});

export const CreateBySpaceWorktreeResponseSchema = z.object({
  type: z.literal("workspace.worktree.create.response"),
  payload: z.object({
    workspace: WorkspaceDescriptorPayloadSchema.nullable(),
    error: z.string().nullable(),
    errorCode: z.string().optional(),
    setupTerminalId: z.string().nullable(),
    setupSkippedReason: z.string().optional(),
    requestId: z.string(),
  }),
});
