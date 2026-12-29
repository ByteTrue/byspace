import { z } from "zod";

export const GitlabMergeFactsSchema = z
  .object({
    forge: z.literal("gitlab"),
    detailedMergeStatus: z.string().nullable().optional().default(null),
    mergeStatus: z.string().nullable().optional().default(null),
    hasConflicts: z.boolean().optional().default(false),
    blockingDiscussionsResolved: z.boolean().optional().default(true),
    approvalsRequired: z.number().optional().default(0),
    approvalsGiven: z.number().optional().default(0),
    pipelineStatus: z.string().nullable().optional().default(null),
    pipelineId: z.number().nullable().optional().default(null),
    pipelineUrl: z.string().nullable().optional().default(null),
    autoMergeMethods: z.array(z.enum(["merge", "squash"])).optional(),
    canCancelAutoMerge: z.boolean().optional().default(false),
    mergeWhenPipelineSucceeds: z.boolean().optional().default(false),
  })
  .passthrough();
