import { z } from "zod";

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
