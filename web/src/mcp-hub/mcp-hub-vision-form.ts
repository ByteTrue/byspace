import type {
  McpHubSecretIntent,
  McpHubVisionSettings,
  McpHubVisionUpdate,
} from "@/protocol/mcp-hub/rpc-schemas";
import {
  headerEditsFrom,
  headerIntents,
  headerRows,
  headersDirty,
  type McpHubHeaderEdit,
  type McpHubHeaderRow,
} from "./mcp-hub-headers";
import { mcpHubUrlError } from "./mcp-hub-url";

// The Vision section of the MCP Hub form: one vendor, chosen by protocol, with a write-only key
// and write-only custom headers. The form model owns the edits; these functions derive and
// serialize them.

export const MCP_HUB_VISION_APIS = [
  "openai-completions",
  "openai-responses",
  "anthropic-messages",
  "google-generative-ai",
] as const;

export type McpHubVisionApi = (typeof MCP_HUB_VISION_APIS)[number];

export interface McpHubVisionEdit {
  api: string;
  baseUrl: string;
  model: string;
  apiKey: { action: McpHubSecretIntent["action"]; value: string };
  headers: McpHubHeaderEdit[];
}

export interface McpHubVisionFormState {
  // "" while no protocol is chosen.
  api: string;
  baseUrl: string;
  baseUrlError: "invalidUrl" | null;
  model: string;
  modelError: "required" | null;
  apiKey: { stored: boolean; action: McpHubSecretIntent["action"]; value: string };
  headers: McpHubHeaderRow[];
}

export const UNCONFIGURED_VISION: McpHubVisionSettings = {
  api: "",
  baseUrl: "",
  model: "",
  apiKey: { set: false },
  headers: {},
};

export function visionEditFrom(vision: McpHubVisionSettings): McpHubVisionEdit {
  return {
    api: vision.api,
    baseUrl: vision.baseUrl,
    model: vision.model,
    apiKey: { action: "keep", value: "" },
    headers: headerEditsFrom(vision.headers),
  };
}

export function visionFormState(
  vision: McpHubVisionSettings,
  edit: McpHubVisionEdit,
): McpHubVisionFormState {
  const baseUrl = edit.baseUrl.trim();
  return {
    api: edit.api,
    baseUrl: edit.baseUrl,
    baseUrlError: baseUrl ? mcpHubUrlError(baseUrl, false) : null,
    model: edit.model,
    modelError: edit.api && !edit.model.trim() ? "required" : null,
    apiKey: { stored: vision.apiKey.set, action: edit.apiKey.action, value: edit.apiKey.value },
    headers: headerRows(edit.headers),
  };
}

export function visionValid(state: McpHubVisionFormState): boolean {
  return (
    state.baseUrlError === null &&
    state.modelError === null &&
    state.headers.every((row) => row.error === null)
  );
}

export function visionDirty(vision: McpHubVisionSettings, edit: McpHubVisionEdit): boolean {
  return (
    edit.api !== vision.api ||
    edit.baseUrl.trim() !== vision.baseUrl ||
    edit.model.trim() !== vision.model ||
    edit.apiKey.action !== "keep" ||
    headersDirty(vision.headers, edit.headers)
  );
}

export function visionUpdate(edit: McpHubVisionEdit): McpHubVisionUpdate {
  return {
    api: edit.api,
    baseUrl: edit.baseUrl.trim(),
    model: edit.model.trim(),
    apiKey:
      edit.apiKey.action === "replace"
        ? { action: "replace", value: edit.apiKey.value }
        : { action: edit.apiKey.action },
    headers: headerIntents(edit.headers),
  };
}
