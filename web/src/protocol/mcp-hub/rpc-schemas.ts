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

// How the Hub reaches one vendor; Vision, every image vendor and the video vendor share it.
const McpHubVendorConnectionSchema = z.object({
  baseUrl: z.string(),
  apiKey: McpHubSecretStateSchema,
  headers: McpHubHeaderStatesSchema,
});

// The web search vendors the daemon accepts, in the order the settings page offers them. The daemon's
// own list is supportedWebVendor in internal/mcphub/config/config.go; a script test keeps the two
// equal.
export const MCP_HUB_WEB_VENDORS = [
  "exa-free",
  "bing",
  "searxng",
  "bocha",
  "tavily",
  "exa",
  "brave",
  "jina",
  "firecrawl",
  "you",
  "deepseek",
  "volcengine",
  "wsa",
  "tinyfish",
] as const;

export const MCP_HUB_VISION_APIS = [
  "openai-completions",
  "openai-responses",
  "anthropic-messages",
  "google-generative-ai",
] as const;

// An empty api means Vision is unconfigured.
const McpHubVisionApiSchema = z.union([z.enum(MCP_HUB_VISION_APIS), z.literal("")]);

export const McpHubVisionSettingsSchema = McpHubVendorConnectionSchema.extend({
  api: McpHubVisionApiSchema,
  model: z.string(),
});

// The Image capability: image vendors with the default vendor, model and resolution, and the
// video vendor.
export const MCP_HUB_IMAGE_APIS = ["openai", "gemini", "dashscope", "ark", "openrouter"] as const;
export const MCP_HUB_IMAGE_RESOLUTIONS = ["1K", "2K", "4K", "auto"] as const;
export const MCP_HUB_VIDEO_APIS = ["openai-videos", "ark"] as const;

const McpHubImageDefaultSchema = z.object({
  vendor: z.string(),
  model: z.string(),
  resolution: z.enum(MCP_HUB_IMAGE_RESOLUTIONS),
});

export const McpHubImageSettingsSchema = z.object({
  default: McpHubImageDefaultSchema,
  outputDir: z.string(),
  vendors: z.record(
    z.string(),
    McpHubVendorConnectionSchema.extend({ api: z.enum(MCP_HUB_IMAGE_APIS) }),
  ),
});

// An empty api means no video vendor.
const McpHubVideoApiSchema = z.union([z.enum(MCP_HUB_VIDEO_APIS), z.literal("")]);

export const McpHubVideoSettingsSchema = McpHubVendorConnectionSchema.extend({
  api: McpHubVideoApiSchema,
  model: z.string(),
  outputDir: z.string(),
});

export const McpHubSettingsSchema = z.object({
  capabilities: McpHubCapabilitiesSchema,
  web: z.object({
    vendors: z.array(z.enum(MCP_HUB_WEB_VENDORS)),
    apiKeys: z.record(z.string(), McpHubSecretStateSchema),
    baseUrls: z.record(z.string(), z.string()),
    // The web fetch proxy counts as a secret because its URL may carry credentials.
    proxy: McpHubSecretStateSchema,
  }),
  vision: McpHubVisionSettingsSchema,
  image: McpHubImageSettingsSchema,
  video: McpHubVideoSettingsSchema,
});

// What a save does to one secret. "keep" leaves the stored value as it is.
export const McpHubSecretIntentSchema = z.discriminatedUnion("action", [
  z.object({ action: z.literal("keep") }),
  z.object({ action: z.literal("replace"), value: z.string().min(1) }),
  z.object({ action: z.literal("clear") }),
]);

export const McpHubHeaderIntentsSchema = z.record(z.string(), McpHubSecretIntentSchema);

// What a save does to one vendor connection.
const McpHubVendorConnectionUpdateSchema = z.object({
  baseUrl: z.string(),
  apiKey: McpHubSecretIntentSchema,
  headers: McpHubHeaderIntentsSchema,
});

export const McpHubVisionUpdateSchema = McpHubVendorConnectionUpdateSchema.extend({
  api: McpHubVisionApiSchema,
  model: z.string(),
});

// The image section of a save replaces the vendor set: a vendor left out is removed with its key.
// The default must name one of the vendors.
const McpHubImageUpdateSchema = z.object({
  default: McpHubImageDefaultSchema,
  outputDir: z.string(),
  vendors: z.record(
    z.string(),
    McpHubVendorConnectionUpdateSchema.extend({ api: z.enum(MCP_HUB_IMAGE_APIS) }),
  ),
});

const McpHubVideoUpdateSchema = McpHubVendorConnectionUpdateSchema.extend({
  api: McpHubVideoApiSchema,
  model: z.string(),
  outputDir: z.string(),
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
      vendors: z.array(z.enum(MCP_HUB_WEB_VENDORS)),
      apiKeys: z.record(z.string(), McpHubSecretIntentSchema),
      baseUrls: z.record(z.string(), z.string()),
      proxy: McpHubSecretIntentSchema,
    })
    .optional(),
  vision: McpHubVisionUpdateSchema.optional(),
  image: McpHubImageUpdateSchema.optional(),
  video: McpHubVideoUpdateSchema.optional(),
});

// Why the daemon could not answer. The settings page turns each into its own copy; the detail stays in
// the daemon log.
export const MCP_HUB_ERROR_CODES = [
  "config_unreadable",
  "request_invalid",
  "settings_rejected",
  "write_failed",
  "internal",
] as const;

const McpHubConfigPayloadSchema = z.discriminatedUnion("status", [
  z.object({
    status: z.literal("ok"),
    requestId: z.string(),
    config: McpHubSettingsSchema,
    // The `mcpServers` JSON entry an agent registers, from the same generator as
    // `byspace mcp-hub config`.
    connectEntry: z.string(),
    setupPrompts: McpHubSetupPromptsSchema,
  }),
  z.object({
    status: z.literal("error"),
    requestId: z.string(),
    error: z.enum(MCP_HUB_ERROR_CODES),
  }),
]);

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
export type McpHubImageSettings = z.infer<typeof McpHubImageSettingsSchema>;
export type McpHubVideoSettings = z.infer<typeof McpHubVideoSettingsSchema>;
export type McpHubImageApi = (typeof MCP_HUB_IMAGE_APIS)[number];
export type McpHubImageResolution = (typeof MCP_HUB_IMAGE_RESOLUTIONS)[number];
export type McpHubVideoApi = (typeof MCP_HUB_VIDEO_APIS)[number];
export type McpHubConfigSetRequest = z.infer<typeof McpHubConfigSetRequestSchema>;
export type McpHubConfigPayload = z.infer<typeof McpHubConfigPayloadSchema>;
export type McpHubConfigResult = Extract<McpHubConfigPayload, { status: "ok" }>;
export type McpHubErrorCode = (typeof MCP_HUB_ERROR_CODES)[number];
export type McpHubWebVendor = (typeof MCP_HUB_WEB_VENDORS)[number];
export type McpHubVisionApi = (typeof MCP_HUB_VISION_APIS)[number];
