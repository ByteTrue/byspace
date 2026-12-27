import type { z } from "zod";
import { AgentSnapshotPayloadSchema, type AgentSnapshotPayload } from "./domains/agent-payloads.js";
import {
  CheckoutCheckDetailsSchema,
  CheckoutForgeGetCheckDetailsResponseSchema,
  CheckoutPipelineSchema,
  CheckoutPipelineStageSchema,
  CheckoutPrStatusResponseSchema,
  CheckoutPrStatusSchema,
  CheckoutStatusUpdateSchema,
  PullRequestTimelineResponseSchema,
  normalizePullRequestTimelineResponse as normalizeTimelineResponse,
  type PullRequestTimelineResponse,
} from "./domains/checkout-messages.js";
import { MutableDaemonConfigSchema, type MutableDaemonConfig } from "./domains/daemon-config.js";
import { ListCommandsResponseSchema } from "./domains/provider-messages.js";
import {
  normalizeTerminalActivity,
  type TerminalActivity,
  type TerminalActivityWire,
} from "./terminal-activity.js";
import {
  type BySpaceConfigRaw,
  type BySpaceMetadataGeneration,
  type BySpaceMetadataGenerationEntry,
} from "./byspace-config-schema.js";
import {
  DirectorySuggestionsResponseSchema,
  FetchWorkspacesResponseMessageSchema,
  ProjectRemoveResponsePayloadSchema,
  WorkspaceDescriptorPayloadSchema,
  WorkspaceGitHubRuntimePayloadSchema,
} from "./domains/workspace-messages.js";

type RawAgentSnapshotPayload = z.infer<typeof AgentSnapshotPayloadSchema>;

export function normalizeAgentSnapshotPayload(raw: RawAgentSnapshotPayload): AgentSnapshotPayload {
  return { ...raw, labels: raw.labels ?? {} };
}

export function normalizeAgentSnapshotPayloadOrNull(
  raw: RawAgentSnapshotPayload | null,
): AgentSnapshotPayload | null {
  return raw === null ? null : normalizeAgentSnapshotPayload(raw);
}

export function normalizeMutableDaemonConfig(
  raw: z.infer<typeof MutableDaemonConfigSchema>,
): MutableDaemonConfig {
  const metadataGeneration = raw.metadataGeneration ?? { providers: [] };
  return {
    ...raw,
    providers: raw.providers ?? {},
    metadataGeneration: {
      ...metadataGeneration,
      providers: metadataGeneration.providers ?? [],
    },
  };
}

export type PullRequestMergeable = "MERGEABLE" | "CONFLICTING" | "UNKNOWN";

export function normalizePullRequestMergeable(value: unknown): PullRequestMergeable {
  return value === "MERGEABLE" || value === "CONFLICTING" || value === "UNKNOWN"
    ? value
    : "UNKNOWN";
}

type RawWorkspaceGitHubRuntimePayload = NonNullable<
  z.infer<typeof WorkspaceGitHubRuntimePayloadSchema>
>;
type RawWorkspaceGitHubPullRequest = NonNullable<RawWorkspaceGitHubRuntimePayload["pullRequest"]>;
export type WorkspaceGitHubRuntimePayload = Omit<
  RawWorkspaceGitHubRuntimePayload,
  "pullRequest"
> & {
  pullRequest?:
    | (Omit<RawWorkspaceGitHubPullRequest, "mergeable"> & {
        mergeable?: PullRequestMergeable;
      })
    | null;
};

export function normalizeWorkspaceGitHubRuntimePayload(
  raw: RawWorkspaceGitHubRuntimePayload | null | undefined,
): WorkspaceGitHubRuntimePayload | null | undefined {
  if (!raw) return raw;
  if (!raw.pullRequest) return raw as WorkspaceGitHubRuntimePayload;
  const { pullRequest, ...rest } = raw;
  const { mergeable, ...pullRequestRest } = pullRequest;
  return {
    ...rest,
    pullRequest: {
      ...pullRequestRest,
      ...(mergeable === undefined ? {} : { mergeable: normalizePullRequestMergeable(mergeable) }),
    },
  };
}

type RawWorkspaceDescriptorPayload = z.infer<typeof WorkspaceDescriptorPayloadSchema>;
export type WorkspaceDescriptorPayload = Omit<
  RawWorkspaceDescriptorPayload,
  "scripts" | "githubRuntime"
> & {
  scripts: NonNullable<RawWorkspaceDescriptorPayload["scripts"]>;
  githubRuntime?: WorkspaceGitHubRuntimePayload | null;
};

export function normalizeWorkspaceDescriptorPayload(
  raw: RawWorkspaceDescriptorPayload,
): WorkspaceDescriptorPayload {
  return {
    ...raw,
    scripts: raw.scripts ?? [],
    githubRuntime: normalizeWorkspaceGitHubRuntimePayload(raw.githubRuntime),
  };
}

type RawProjectRemoveResponsePayload = z.infer<typeof ProjectRemoveResponsePayloadSchema>;
export type ProjectRemoveResponsePayload = Omit<
  RawProjectRemoveResponsePayload,
  "removedWorkspaceIds"
> & { removedWorkspaceIds: NonNullable<RawProjectRemoveResponsePayload["removedWorkspaceIds"]> };

export function normalizeProjectRemoveResponsePayload(
  raw: RawProjectRemoveResponsePayload,
): ProjectRemoveResponsePayload {
  return { ...raw, removedWorkspaceIds: raw.removedWorkspaceIds ?? [] };
}

type RawFetchWorkspacesPayload = z.infer<typeof FetchWorkspacesResponseMessageSchema>["payload"];
export type FetchWorkspacesResponseMessagePayload = Omit<
  RawFetchWorkspacesPayload,
  "entries" | "emptyProjects"
> & {
  entries: WorkspaceDescriptorPayload[];
  emptyProjects: NonNullable<RawFetchWorkspacesPayload["emptyProjects"]>;
};

export function normalizeFetchWorkspacesResponsePayload(
  raw: RawFetchWorkspacesPayload,
): FetchWorkspacesResponseMessagePayload {
  return {
    ...raw,
    entries: raw.entries.map(normalizeWorkspaceDescriptorPayload),
    emptyProjects: raw.emptyProjects ?? [],
  };
}

type RawDirectorySuggestionsPayload = z.infer<typeof DirectorySuggestionsResponseSchema>["payload"];
export type DirectorySuggestionsResponsePayload = Omit<
  RawDirectorySuggestionsPayload,
  "entries"
> & { entries: NonNullable<RawDirectorySuggestionsPayload["entries"]> };

export function normalizeDirectorySuggestionsResponsePayload(
  raw: RawDirectorySuggestionsPayload,
): DirectorySuggestionsResponsePayload {
  return { ...raw, entries: raw.entries ?? [] };
}

export type ProjectDirectoryErrorCode = "directory_not_found" | null;

export function normalizeProjectDirectoryErrorCode(value: unknown): ProjectDirectoryErrorCode {
  return value === "directory_not_found" ? value : null;
}

type RawCheckoutPrStatus = z.infer<typeof CheckoutPrStatusSchema>;
export type CheckoutPrStatus = Omit<RawCheckoutPrStatus, "mergeable" | "checks"> & {
  mergeable: PullRequestMergeable;
  checks: NonNullable<RawCheckoutPrStatus["checks"]>;
};

export function normalizeCheckoutPrStatus(raw: RawCheckoutPrStatus): CheckoutPrStatus {
  return {
    ...raw,
    mergeable: normalizePullRequestMergeable(raw.mergeable),
    checks: raw.checks ?? [],
  };
}

type RawCheckoutPrStatusPayload = z.infer<typeof CheckoutPrStatusResponseSchema>["payload"];
export type CheckoutPrStatusPayload = Omit<RawCheckoutPrStatusPayload, "status"> & {
  status: CheckoutPrStatus | null;
};

export function normalizeCheckoutPrStatusPayload(
  raw: RawCheckoutPrStatusPayload,
): CheckoutPrStatusPayload {
  return {
    ...raw,
    status: raw.status === null ? null : normalizeCheckoutPrStatus(raw.status),
  };
}

type RawCheckoutPipelineStage = z.infer<typeof CheckoutPipelineStageSchema>;
export type CheckoutPipelineStage = Omit<RawCheckoutPipelineStage, "jobs"> & {
  jobs: NonNullable<RawCheckoutPipelineStage["jobs"]>;
};
type RawCheckoutPipeline = z.infer<typeof CheckoutPipelineSchema>;
export type CheckoutPipeline = Omit<RawCheckoutPipeline, "stages"> & {
  stages: CheckoutPipelineStage[];
};

function normalizeCheckoutPipelineStage(stage: RawCheckoutPipelineStage): CheckoutPipelineStage {
  return { ...stage, jobs: stage.jobs ?? [] };
}

export function normalizeCheckoutPipeline(raw: RawCheckoutPipeline): CheckoutPipeline {
  return {
    ...raw,
    stages: (raw.stages ?? []).map(normalizeCheckoutPipelineStage),
  };
}

type RawCheckoutCheckDetails = z.infer<typeof CheckoutCheckDetailsSchema>;
export type CheckoutCheckDetails = Omit<
  RawCheckoutCheckDetails,
  "annotations" | "failedJobs" | "pipeline"
> & {
  annotations: NonNullable<RawCheckoutCheckDetails["annotations"]>;
  failedJobs: NonNullable<RawCheckoutCheckDetails["failedJobs"]>;
  pipeline?: CheckoutPipeline | null;
};

export function normalizeCheckoutCheckDetails(raw: RawCheckoutCheckDetails): CheckoutCheckDetails {
  const { annotations, failedJobs, pipeline, ...rest } = raw;
  return {
    ...rest,
    annotations: annotations ?? [],
    failedJobs: failedJobs ?? [],
    ...(pipeline === undefined
      ? {}
      : { pipeline: pipeline === null ? null : normalizeCheckoutPipeline(pipeline) }),
  };
}

type RawCheckoutCheckDetailsResponsePayload = z.infer<
  typeof CheckoutForgeGetCheckDetailsResponseSchema
>["payload"];
export type CheckoutForgeGetCheckDetailsResponsePayload = Omit<
  RawCheckoutCheckDetailsResponsePayload,
  "details"
> & { details: CheckoutCheckDetails | null };

export function normalizeCheckoutForgeGetCheckDetailsResponsePayload(
  raw: RawCheckoutCheckDetailsResponsePayload,
): CheckoutForgeGetCheckDetailsResponsePayload {
  return {
    ...raw,
    details: raw.details == null ? null : normalizeCheckoutCheckDetails(raw.details),
  };
}

type RawCheckoutStatusUpdate = z.infer<typeof CheckoutStatusUpdateSchema>;
export type CheckoutStatusUpdate = Omit<RawCheckoutStatusUpdate, "payload"> & {
  payload: RawCheckoutStatusUpdate["payload"] & {
    prStatus?: CheckoutPrStatusPayload;
  };
};

export function normalizeCheckoutStatusUpdate(raw: RawCheckoutStatusUpdate): CheckoutStatusUpdate {
  const { prStatus, ...payload } = raw.payload;
  return {
    ...raw,
    payload: {
      ...payload,
      ...(prStatus ? { prStatus: normalizeCheckoutPrStatusPayload(prStatus) } : {}),
    },
  };
}

export function normalizePullRequestTimelineResponse(
  raw: z.infer<typeof PullRequestTimelineResponseSchema>,
): PullRequestTimelineResponse {
  return normalizeTimelineResponse(raw);
}

type RawSlashCommand = z.infer<typeof ListCommandsResponseSchema>["payload"]["commands"][number];
export type AgentSlashCommand = Omit<RawSlashCommand, "kind"> & {
  kind?: "command" | "skill";
};

export function normalizeAgentSlashCommand(raw: RawSlashCommand): AgentSlashCommand {
  if (raw.kind === undefined) return raw as AgentSlashCommand;
  return { ...raw, kind: raw.kind === "skill" ? "skill" : "command" };
}

type TerminalInfoBase<T> = T extends { activity?: TerminalActivityWire | null }
  ? Omit<T, "activity"> & { activity?: TerminalActivity | null }
  : T;

export function normalizeTerminalInfoFields<T extends { activity?: TerminalActivityWire | null }>(
  raw: T,
): TerminalInfoBase<T> {
  if (raw.activity === undefined || raw.activity === null) return raw as TerminalInfoBase<T>;
  return { ...raw, activity: normalizeTerminalActivity(raw.activity) } as TerminalInfoBase<T>;
}

function objectRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  return Object.fromEntries(Object.entries(value));
}

function normalizeBySpaceMetadataGenerationEntry(value: unknown): BySpaceMetadataGenerationEntry {
  const record = objectRecord(value);
  if (!record) return {};
  const { instructions, ...rest } = record;
  if (instructions === undefined) return rest;
  if (typeof instructions !== "string") return {};
  return { ...rest, instructions };
}

export function normalizeBySpaceMetadataGeneration(value: unknown): BySpaceMetadataGeneration {
  const record = objectRecord(value);
  if (!record) return {};
  const { title, branchName, commitMessage, pullRequest, ...rest } = record;
  const out: BySpaceMetadataGeneration = { ...rest };
  if ("title" in record) out.title = normalizeBySpaceMetadataGenerationEntry(title);
  if ("branchName" in record) out.branchName = normalizeBySpaceMetadataGenerationEntry(branchName);
  if ("commitMessage" in record) {
    out.commitMessage = normalizeBySpaceMetadataGenerationEntry(commitMessage);
  }
  if ("pullRequest" in record) {
    out.pullRequest = normalizeBySpaceMetadataGenerationEntry(pullRequest);
  }
  return out;
}

export function normalizeBySpaceConfigRaw(raw: unknown): BySpaceConfigRaw {
  const record = objectRecord(raw);
  if (!record) return {};
  const { metadataGeneration, ...rest } = record;
  const out: BySpaceConfigRaw = { ...rest };
  if (metadataGeneration !== undefined) {
    out.metadataGeneration = normalizeBySpaceMetadataGeneration(metadataGeneration);
  }
  return out;
}
