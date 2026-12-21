import { z } from "zod";

export const ProviderInstallationSchema = z.object({
  status: z.enum(["installed", "not_installed", "unsupported", "error"]),
  version: z.string(),
  installUrl: z.string(),
  updateUrl: z.string(),
  canUpdate: z.boolean(),
  message: z.string(),
});
export const ProviderInstallationCheckSchema = z.object({
  status: z.enum(["current", "available", "unknown", "unsupported", "error"]),
  versions: z.array(z.string()),
  message: z.string(),
});
export const ProviderInstallationOperationSchema = z.object({
  id: z.string(),
  status: z.enum(["running", "succeeded", "failed", "cancelled"]),
  output: z.string(),
  truncated: z.boolean(),
  message: z.string(),
  startedAt: z.string(),
  finishedAt: z.string(),
});
const identity = { provider: z.string().min(1), requestId: z.string() };
export const ProviderInstallationInspectRequestSchema = z
  .object({
    type: z.literal("provider.installation.inspect.request"),
    ...identity,
    refresh: z.boolean(),
  })
  .strict();
export const ProviderInstallationCheckRequestSchema = z
  .object({
    type: z.literal("provider.installation.check.request"),
    ...identity,
    refresh: z.boolean(),
  })
  .strict();
export const ProviderInstallationUpdateRequestSchema = z
  .object({
    type: z.literal("provider.installation.update.request"),
    ...identity,
  })
  .strict();
export const ProviderInstallationGetUpdateRequestSchema = z
  .object({
    type: z.literal("provider.installation.get_update.request"),
    ...identity,
  })
  .strict();
export const ProviderInstallationCancelUpdateRequestSchema = z
  .object({
    type: z.literal("provider.installation.cancel_update.request"),
    ...identity,
    operationId: z.string(),
  })
  .strict();
const response = { ...identity, error: z.string().nullable() };
export const ProviderInstallationInspectResponseSchema = z.object({
  type: z.literal("provider.installation.inspect.response"),
  payload: z.object({ ...response, installation: ProviderInstallationSchema.optional() }),
});
export const ProviderInstallationCheckResponseSchema = z.object({
  type: z.literal("provider.installation.check.response"),
  payload: z.object({ ...response, check: ProviderInstallationCheckSchema.optional() }),
});
export const ProviderInstallationUpdateResponseSchema = z.object({
  type: z.literal("provider.installation.update.response"),
  payload: z.object({
    ...response,
    operation: ProviderInstallationOperationSchema.nullable().optional(),
  }),
});
export const ProviderInstallationGetUpdateResponseSchema = z.object({
  type: z.literal("provider.installation.get_update.response"),
  payload: z.object({
    ...response,
    operation: ProviderInstallationOperationSchema.nullable().optional(),
  }),
});
export const ProviderInstallationCancelUpdateResponseSchema = z.object({
  type: z.literal("provider.installation.cancel_update.response"),
  payload: z.object({
    ...response,
    operation: ProviderInstallationOperationSchema.nullable().optional(),
  }),
});
export type ProviderInstallation = z.infer<typeof ProviderInstallationSchema>;
export type ProviderInstallationCheck = z.infer<typeof ProviderInstallationCheckSchema>;
export type ProviderInstallationOperation = z.infer<typeof ProviderInstallationOperationSchema>;
