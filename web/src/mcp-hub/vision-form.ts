import type {
  McpHubSecretIntent,
  McpHubVisionApi,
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
} from "./headers";
import { mcpHubUrlError } from "./url";

// The Vision section of the MCP Hub form: one vendor, chosen by protocol, with a write-only key
// and write-only custom headers. The form model owns the edits; these functions derive and
// serialize them.

export interface McpHubVisionEdit {
  api: McpHubVisionApi | "";
  baseUrl: string;
  model: string;
  // Whether the user has been in the model field; a missing model is only shown as an error then.
  modelTouched: boolean;
  apiKey: { action: McpHubSecretIntent["action"]; value: string };
  headers: McpHubHeaderEdit[];
}

export interface McpHubVisionFormState {
  // "" while no protocol is chosen.
  api: McpHubVisionApi | "";
  baseUrl: string;
  baseUrlError: "invalidUrl" | null;
  model: string;
  modelError: "required" | null;
  apiKey: { stored: boolean; action: McpHubSecretIntent["action"]; value: string };
  headers: McpHubHeaderRow[];
  valid: boolean;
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
    modelTouched: false,
    apiKey: { action: "keep", value: "" },
    headers: headerEditsFrom(vision.headers),
  };
}

export function visionFormState(
  vision: McpHubVisionSettings,
  edit: McpHubVisionEdit,
): McpHubVisionFormState {
  const baseUrl = edit.baseUrl.trim();
  const baseUrlError = baseUrl ? mcpHubUrlError(baseUrl, false) : null;
  const modelMissing = edit.api !== "" && !edit.model.trim();
  const headers = headerRows(edit.headers);
  return {
    api: edit.api,
    baseUrl: edit.baseUrl,
    baseUrlError,
    model: edit.model,
    modelError: modelMissing && edit.modelTouched ? "required" : null,
    apiKey: { stored: vision.apiKey.set, action: edit.apiKey.action, value: edit.apiKey.value },
    headers,
    valid: baseUrlError === null && !modelMissing && headers.every((row) => row.error === null),
  };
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
