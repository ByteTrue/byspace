import { z } from "zod";

const TCP_PORT_RANGE_PATTERN = /^(\d{1,5})-(\d{1,5})$/;

export const BySpaceServicePortAllocationSchema = z
  .object({
    range: z.string().trim().regex(TCP_PORT_RANGE_PATTERN).optional(),
    portScript: z.string().trim().min(1).optional(),
  })
  .strict()
  .refine(
    (value) => value.range !== undefined || value.portScript !== undefined,
    "Expected range or portScript",
  )
  .refine((value) => {
    if (!value.range) return true;
    const match = TCP_PORT_RANGE_PATTERN.exec(value.range);
    if (!match) return false;
    const start = Number(match[1]);
    const end = Number(match[2]);
    return start >= 1 && end <= 65_535 && start <= end;
  }, "Expected an inclusive TCP port range from 1-65535");

export const BySpaceLifecycleCommandRawSchema = z.union([z.string(), z.array(z.string())]);

export const BySpaceScriptEntryRawSchema = z
  .object({
    type: z.unknown().optional(),
    command: z.unknown().optional(),
    port: z.unknown().optional(),
  })
  .passthrough();

export const BySpaceWorktreeConfigRawSchema = z
  .object({
    setup: BySpaceLifecycleCommandRawSchema.optional(),
    teardown: BySpaceLifecycleCommandRawSchema.optional(),
    terminals: z.unknown().optional(),
    servicePorts: BySpaceServicePortAllocationSchema.optional(),
  })
  .passthrough();

export const BySpaceMetadataGenerationEntrySchema = z
  .object({
    instructions: z.string().optional(),
  })
  .passthrough();

// Raw config is arbitrary JSON from byspace.json, so unknown or malformed metadata entries
// stay readable here and are normalized by the consumer after validation.
export const BySpaceMetadataGenerationSchema = z
  .object({
    title: z.unknown().optional(),
    branchName: z.unknown().optional(),
    commitMessage: z.unknown().optional(),
    pullRequest: z.unknown().optional(),
  })
  .passthrough();

export const BySpaceConfigRawSchema = z
  .object({
    worktree: BySpaceWorktreeConfigRawSchema.optional(),
    scripts: z.record(z.string(), BySpaceScriptEntryRawSchema).optional(),
    metadataGeneration: BySpaceMetadataGenerationSchema.optional(),
  })
  .passthrough();

export const BySpaceConfigRevisionSchema = z.object({
  mtimeMs: z.number(),
  size: z.number(),
});

export const ProjectConfigRpcErrorSchema = z.discriminatedUnion("code", [
  z.object({ code: z.literal("project_not_found") }),
  z.object({
    code: z.literal("invalid_project_config"),
    reason: z.literal("conflicting_files").optional(),
  }),
  z.object({
    code: z.literal("stale_project_config"),
    currentRevision: BySpaceConfigRevisionSchema.nullable(),
  }),
  z.object({ code: z.literal("write_failed") }),
]);

export interface BySpaceScriptEntryRaw {
  type?: unknown;
  command?: unknown;
  port?: unknown;
  [key: string]: unknown;
}
export interface BySpaceMetadataGenerationEntry {
  instructions?: string;
  [key: string]: unknown;
}
export interface BySpaceMetadataGeneration {
  title?: BySpaceMetadataGenerationEntry;
  branchName?: BySpaceMetadataGenerationEntry;
  commitMessage?: BySpaceMetadataGenerationEntry;
  pullRequest?: BySpaceMetadataGenerationEntry;
  [key: string]: unknown;
}
export type BySpaceServicePortAllocation = z.infer<typeof BySpaceServicePortAllocationSchema>;
export interface BySpaceConfigRaw {
  worktree?: z.infer<typeof BySpaceWorktreeConfigRawSchema>;
  scripts?: Record<string, BySpaceScriptEntryRaw>;
  metadataGeneration?: BySpaceMetadataGeneration;
  [key: string]: unknown;
}
export type BySpaceConfigRevision = z.infer<typeof BySpaceConfigRevisionSchema>;
export type ProjectConfigRpcError = z.infer<typeof ProjectConfigRpcErrorSchema>;
