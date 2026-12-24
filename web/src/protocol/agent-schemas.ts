import { z } from "zod";

// Leaf schema module shared by `agent-types.ts` and `messages.ts`. Keeping these declarations
// here breaks the agent-types <-> messages type cycle and lets protocol modules depend on the
// narrow agent shapes without importing the whole message barrel.

export const AgentModeSchema = z.object({
  id: z.string(),
  label: z.string(),
  description: z.string().optional(),
  icon: z.string().optional(),
  colorTier: z.string().optional(),
  permissionTier: z.enum(["planning", "safe", "moderate", "dangerous"]).optional(),
  isUnattended: z.boolean().optional(),
});

export const AgentPermissionUpdateSchema = z.record(z.string(), z.unknown());

export const AgentPermissionResponseSchema = z.discriminatedUnion("behavior", [
  z.object({
    behavior: z.literal("allow"),
    metadata: z.record(z.string(), z.unknown()).optional(),
    selectedActionId: z.string().optional(),
    updatedInput: z.record(z.string(), z.unknown()).optional(),
    updatedPermissions: z.array(AgentPermissionUpdateSchema).optional(),
  }),
  z.object({
    behavior: z.literal("deny"),
    metadata: z.record(z.string(), z.unknown()).optional(),
    selectedActionId: z.string().optional(),
    message: z.string().optional(),
    interrupt: z.boolean().optional(),
  }),
]);

export type AgentMode = z.infer<typeof AgentModeSchema>;
export type AgentPermissionResponse = z.infer<typeof AgentPermissionResponseSchema>;

export {
  AgentAttachmentSchema,
  AgentAttachmentsSchema,
  ExternalResourceAttachmentMetadataSchema,
  ForgeChangeRequestAttachmentSchema,
  ForgeIssueAttachmentSchema,
  ReviewAttachmentCommentSchema,
  ReviewAttachmentContextLineSchema,
  ReviewAttachmentSchema,
  TextAttachmentSchema,
  UploadedFileAttachmentSchema,
  type AgentAttachment,
  type ExternalResourceAttachmentMetadata,
  type ForgeChangeRequestAttachment,
  type ForgeIssueAttachment,
  type ReviewAttachment,
  type ReviewAttachmentComment,
  type ReviewAttachmentContextLine,
  type TextAttachment,
  type UploadedFileAttachment,
} from "./agent-attachments.js";
