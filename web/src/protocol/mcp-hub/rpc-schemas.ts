import { z } from "zod";

// The MCP Hub's settings as the daemon sends them: every secret is reduced to whether it is set,
// so the settings page can replace or clear a key but never read it back.
export const McpHubSecretStateSchema = z.object({ set: z.boolean() });

export const McpHubCapabilitiesSchema = z.object({
  vision: z.boolean(),
  image: z.boolean(),
  webSearch: z.boolean(),
});

// Custom request headers count as secrets, since gateways take keys in them: the view names the
// stored headers, and a save sends the whole header set with an intent per name. A name left out
// is dropped, and "keep" needs a stored value.
export const McpHubHeaderStatesSchema = z.record(z.string(), McpHubSecretStateSchema);

// Vision's vendor. `api` is one of the four vision protocols, or "" while Vision is unconfigured.
export const McpHubVisionSettingsSchema = z.object({
  api: z.string(),
  baseUrl: z.string(),
  model: z.string(),
  apiKey: McpHubSecretStateSchema,
  headers: McpHubHeaderStatesSchema,
});

export const McpHubSettingsSchema = z.object({
  capabilities: McpHubCapabilitiesSchema,
  web: z.object({
    vendors: z.array(z.string()),
    apiKeys: z.record(z.string(), McpHubSecretStateSchema),
    baseUrls: z.record(z.string(), z.string()),
    // The web fetch proxy counts as a secret because its URL may carry credentials.
    proxy: McpHubSecretStateSchema,
  }),
  vision: McpHubVisionSettingsSchema,
});

// What a save does to one secret. "keep" leaves the stored value as it is.
export const McpHubSecretIntentSchema = z.discriminatedUnion("action", [
  z.object({ action: z.literal("keep") }),
  z.object({ action: z.literal("replace"), value: z.string().min(1) }),
  z.object({ action: z.literal("clear") }),
]);

export const McpHubHeaderIntentsSchema = z.record(z.string(), McpHubSecretIntentSchema);

export const McpHubVisionUpdateSchema = z.object({
  api: z.string(),
  baseUrl: z.string(),
  model: z.string(),
  apiKey: McpHubSecretIntentSchema,
  headers: McpHubHeaderIntentsSchema,
});

export const McpHubSetupPromptsSchema = z.object({
  en: z.string(),
  "zh-CN": z.string(),
});

export const McpHubConfigGetRequestSchema = z.object({
  type: z.literal("mcp_hub.config.get.request"),
  requestId: z.string(),
});

// A section left out of a save stays as it is on the daemon, secrets included, so a page that
// edits only some sections can't drop the others. A vendor without an apiKeys entry keeps its key.
export const McpHubConfigSetRequestSchema = z.object({
  type: z.literal("mcp_hub.config.set.request"),
  requestId: z.string(),
  capabilities: McpHubCapabilitiesSchema.partial().optional(),
  web: z
    .object({
      vendors: z.array(z.string()),
      apiKeys: z.record(z.string(), McpHubSecretIntentSchema),
      baseUrls: z.record(z.string(), z.string()),
      proxy: McpHubSecretIntentSchema,
    })
    .optional(),
  vision: McpHubVisionUpdateSchema.optional(),
});

const McpHubConfigPayloadSchema = z.object({
  requestId: z.string(),
  config: McpHubSettingsSchema.nullable(),
  // The `mcpServers` JSON entry an agent registers, from the same generator as
  // `byspace mcp-hub config`.
  connectEntry: z.string().nullable(),
  setupPrompts: McpHubSetupPromptsSchema.nullable(),
  error: z.string().nullable(),
});

export const McpHubConfigGetResponseSchema = z.object({
  type: z.literal("mcp_hub.config.get.response"),
  payload: McpHubConfigPayloadSchema,
});

export const McpHubConfigSetResponseSchema = z.object({
  type: z.literal("mcp_hub.config.set.response"),
  payload: McpHubConfigPayloadSchema,
});

export type McpHubSettings = z.infer<typeof McpHubSettingsSchema>;
export type McpHubSecretIntent = z.infer<typeof McpHubSecretIntentSchema>;
export type McpHubVisionSettings = z.infer<typeof McpHubVisionSettingsSchema>;
export type McpHubVisionUpdate = z.infer<typeof McpHubVisionUpdateSchema>;
export type McpHubConfigSetRequest = z.infer<typeof McpHubConfigSetRequestSchema>;
export type McpHubConfigPayload = z.infer<typeof McpHubConfigPayloadSchema>;
