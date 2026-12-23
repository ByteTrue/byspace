import type { z } from "zod";
import type {
  ProviderInstallationCancelUpdateResponseSchema,
  ProviderInstallationCheckResponseSchema,
  ProviderInstallationCheckSchema,
  ProviderInstallationGetUpdateResponseSchema,
  ProviderInstallationInspectResponseSchema,
  ProviderInstallationOperationSchema,
  ProviderInstallationSchema,
  ProviderInstallationUpdateResponseSchema,
} from "./messages.js";

export type ProviderInstallation = z.infer<typeof ProviderInstallationSchema>;
export type ProviderInstallationCheck = z.infer<typeof ProviderInstallationCheckSchema>;
export type ProviderInstallationOperation = z.infer<typeof ProviderInstallationOperationSchema>;
export type ProviderInstallationInspectResponse = z.infer<
  typeof ProviderInstallationInspectResponseSchema
>;
export type ProviderInstallationCheckResponse = z.infer<
  typeof ProviderInstallationCheckResponseSchema
>;
export type ProviderInstallationUpdateResponse = z.infer<
  typeof ProviderInstallationUpdateResponseSchema
>;
export type ProviderInstallationGetUpdateResponse = z.infer<
  typeof ProviderInstallationGetUpdateResponseSchema
>;
export type ProviderInstallationCancelUpdateResponse = z.infer<
  typeof ProviderInstallationCancelUpdateResponseSchema
>;
