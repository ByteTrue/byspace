import { z } from "zod";
import {
  BySpaceConfigRawSchema,
  BySpaceScriptEntryRawSchema,
  BySpaceWorktreeConfigRawSchema,
} from "@/protocol/byspace-config-schema";

export function normalizeLifecycleCommands(commands: unknown): string[] {
  if (typeof commands === "string") {
    return commands.trim().length > 0 ? [commands] : [];
  }
  if (!Array.isArray(commands)) {
    return [];
  }
  return commands.filter((command): command is string => {
    return typeof command === "string" && command.trim().length > 0;
  });
}

const NormalizedMetadataGenerationEntrySchema = z
  .object({
    instructions: z.string().optional(),
  })
  .passthrough()
  .catch({});

const NormalizedMetadataGenerationSchema = z
  .object({
    title: NormalizedMetadataGenerationEntrySchema.optional(),
    branchName: NormalizedMetadataGenerationEntrySchema.optional(),
    commitMessage: NormalizedMetadataGenerationEntrySchema.optional(),
    pullRequest: NormalizedMetadataGenerationEntrySchema.optional(),
  })
  .passthrough()
  .catch({});

const WorktreeConfigSchema = BySpaceWorktreeConfigRawSchema.extend({
  setup: z.unknown().optional().transform(normalizeLifecycleCommands),
  teardown: z.unknown().optional().transform(normalizeLifecycleCommands),
})
  .passthrough()
  .catch({ setup: [], teardown: [] });

const ScriptEntrySchema = BySpaceScriptEntryRawSchema.catch({});

const BySpaceConfigWithNormalizedMetadataSchema = BySpaceConfigRawSchema.extend({
  metadataGeneration: NormalizedMetadataGenerationSchema.optional(),
});

const BySpaceConfigSchema = BySpaceConfigWithNormalizedMetadataSchema.extend({
  worktree: WorktreeConfigSchema.optional(),
  scripts: z.record(z.string(), ScriptEntrySchema).optional().catch({}),
})
  .passthrough()
  .catch({});

export type BySpaceConfig = z.infer<typeof BySpaceConfigSchema>;

export function normalizeBySpaceScriptEntry(value: unknown) {
  return ScriptEntrySchema.parse(value);
}

export function normalizeBySpaceWorktreeConfig(value: unknown) {
  return WorktreeConfigSchema.parse(value);
}

export function normalizeBySpaceConfig(value: unknown): BySpaceConfig {
  return BySpaceConfigSchema.parse(value);
}
