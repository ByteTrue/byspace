import type {
  McpHubConfigSetRequest,
  McpHubImageApi,
  McpHubImageResolution,
  McpHubImageSettings,
  McpHubSecretIntent,
  McpHubVideoApi,
  McpHubVideoSettings,
} from "@/protocol/mcp-hub/rpc-schemas";
import { isAbsolutePath, urlError, type McpHubFieldError } from "./mcp-hub-field-validation";

// The Image section of the MCP Hub settings form: image vendors with the default vendor, model and
// resolution, and the video vendor. The settings form model holds these edits and applies the
// actions below; this module owns their meaning, validation and the save they produce.

export type McpHubImageFieldError =
  | McpHubFieldError
  | "notAbsolute"
  | "invalidHeaderName"
  | "duplicateHeader";

export interface McpHubImageSecretField {
  stored: boolean;
  action: McpHubSecretIntent["action"];
  value: string;
}

// A custom header. Its value is write-only like a key: a stored header can only be kept, given a
// new value, or removed, and its name is fixed.
export interface McpHubHeaderRow {
  id: string;
  name: string;
  stored: boolean;
  value: string;
  nameError: McpHubImageFieldError | null;
  valueError: McpHubImageFieldError | null;
}

export interface McpHubImageVendorRow {
  vendor: string;
  api: McpHubImageApi;
  baseUrl: string;
  baseUrlError: McpHubImageFieldError | null;
  apiKey: McpHubImageSecretField;
  headers: McpHubHeaderRow[];
}

export interface McpHubVideoSection {
  api: McpHubVideoApi | "";
  baseUrl: string;
  baseUrlError: McpHubImageFieldError | null;
  apiKey: McpHubImageSecretField;
  model: string;
  modelError: McpHubImageFieldError | null;
  outputDir: string;
  outputDirError: McpHubImageFieldError | null;
  headers: McpHubHeaderRow[];
}

export interface McpHubImageSection {
  vendors: McpHubImageVendorRow[];
  defaultVendor: string;
  defaultVendorError: McpHubImageFieldError | null;
  model: string;
  modelError: McpHubImageFieldError | null;
  resolution: McpHubImageResolution;
  outputDir: string;
  outputDirError: McpHubImageFieldError | null;
  video: McpHubVideoSection;
  valid: boolean;
}

export type McpHubHeaderOwner = { kind: "imageVendor"; vendor: string } | { kind: "video" };

export type McpHubImageAction =
  | { type: "addVendor"; api: McpHubImageApi }
  | { type: "removeVendor"; vendor: string }
  | { type: "setVendorApi"; vendor: string; api: McpHubImageApi }
  | { type: "setVendorBaseUrl"; vendor: string; value: string }
  | { type: "setVendorKey"; vendor: string; value: string }
  | { type: "clearVendorKey"; vendor: string }
  | { type: "keepVendorKey"; vendor: string }
  | { type: "setDefaultVendor"; vendor: string }
  | { type: "setModel"; value: string }
  | { type: "setResolution"; value: McpHubImageResolution }
  | { type: "setOutputDir"; value: string }
  | { type: "setVideoApi"; api: McpHubVideoApi | "" }
  | { type: "setVideoBaseUrl"; value: string }
  | { type: "setVideoKey"; value: string }
  | { type: "clearVideoKey" }
  | { type: "keepVideoKey" }
  | { type: "setVideoModel"; value: string }
  | { type: "setVideoOutputDir"; value: string }
  | { type: "addHeader"; owner: McpHubHeaderOwner }
  | { type: "removeHeader"; owner: McpHubHeaderOwner; id: string }
  | { type: "setHeaderName"; owner: McpHubHeaderOwner; id: string; name: string }
  | { type: "setHeaderValue"; owner: McpHubHeaderOwner; id: string; value: string };

export type McpHubImageUpdate = Pick<McpHubConfigSetRequest, "image" | "video">;

interface SecretEdit {
  action: McpHubSecretIntent["action"];
  value: string;
}

interface HeaderEdit {
  id: string;
  name: string;
  stored: boolean;
  value: string;
}

interface VendorEdit {
  name: string;
  api: McpHubImageApi;
  baseUrl: string;
  // Whether the daemon holds a key for this vendor. A vendor added in this form never does, even
  // when it reuses the name of a removed one.
  keyStored: boolean;
  apiKey: SecretEdit;
  headers: HeaderEdit[];
}

interface VideoEdit {
  api: McpHubVideoApi | "";
  baseUrl: string;
  keyStored: boolean;
  apiKey: SecretEdit;
  model: string;
  outputDir: string;
  headers: HeaderEdit[];
}

export interface McpHubImageEdits {
  vendors: VendorEdit[];
  defaultVendor: string;
  model: string;
  resolution: McpHubImageResolution;
  outputDir: string;
  video: VideoEdit;
  // Source of header row ids, which only need to be unique within the form.
  nextHeaderId: number;
}

const KEEP: SecretEdit = { action: "keep", value: "" };
// RFC 9110 token characters.
const HEADER_NAME = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;

function storedHeaders(
  headers: Record<string, { set: boolean }>,
  firstId: number,
): { headers: HeaderEdit[]; nextId: number } {
  const rows = Object.keys(headers).map((name, index) => ({
    id: String(firstId + index),
    name,
    stored: true,
    value: "",
  }));
  return { headers: rows, nextId: firstId + rows.length };
}

export function imageEditsFrom(
  image: McpHubImageSettings,
  video: McpHubVideoSettings,
): McpHubImageEdits {
  let nextId = 0;
  const vendors = Object.entries(image.vendors).map(([name, vendor]) => {
    const headers = storedHeaders(vendor.headers, nextId);
    nextId = headers.nextId;
    return {
      name,
      api: vendor.api,
      baseUrl: vendor.baseUrl,
      keyStored: vendor.apiKey.set,
      apiKey: KEEP,
      headers: headers.headers,
    };
  });
  const videoHeaders = storedHeaders(video.headers, nextId);
  return {
    vendors,
    defaultVendor: image.default.vendor,
    model: image.default.model,
    resolution: image.default.resolution,
    outputDir: image.outputDir,
    video: {
      api: video.api,
      baseUrl: video.baseUrl,
      keyStored: video.apiKey.set,
      apiKey: KEEP,
      model: video.model,
      outputDir: video.outputDir,
      headers: videoHeaders.headers,
    },
    nextHeaderId: videoHeaders.nextId,
  };
}

// What the form shows before the configuration arrives.
export function emptyImageEdits(): McpHubImageEdits {
  return imageEditsFrom(
    { default: { vendor: "", model: "", resolution: "auto" }, outputDir: "", vendors: {} },
    { api: "", baseUrl: "", apiKey: { set: false }, model: "", outputDir: "", headers: {} },
  );
}

function secretEdit(value: string): SecretEdit {
  return value === "" ? KEEP : { action: "replace", value };
}

function vendorName(vendors: readonly VendorEdit[], api: McpHubImageApi): string {
  const taken = new Set(vendors.map((vendor) => vendor.name));
  let name: string = api;
  for (let suffix = 2; taken.has(name); suffix += 1) {
    name = `${api}-${suffix}`;
  }
  return name;
}

function updateVendor(
  edits: McpHubImageEdits,
  name: string,
  change: (vendor: VendorEdit) => VendorEdit,
): McpHubImageEdits {
  return {
    ...edits,
    vendors: edits.vendors.map((vendor) => (vendor.name === name ? change(vendor) : vendor)),
  };
}

function updateHeaders(
  edits: McpHubImageEdits,
  owner: McpHubHeaderOwner,
  change: (headers: HeaderEdit[]) => HeaderEdit[],
): McpHubImageEdits {
  if (owner.kind === "video") {
    return { ...edits, video: { ...edits.video, headers: change(edits.video.headers) } };
  }
  return updateVendor(edits, owner.vendor, (vendor) => ({
    ...vendor,
    headers: change(vendor.headers),
  }));
}

function updateHeader(
  edits: McpHubImageEdits,
  owner: McpHubHeaderOwner,
  id: string,
  change: (header: HeaderEdit) => HeaderEdit,
): McpHubImageEdits {
  return updateHeaders(edits, owner, (headers) =>
    headers.map((header) => (header.id === id ? change(header) : header)),
  );
}

export function applyImageAction(
  edits: McpHubImageEdits,
  action: McpHubImageAction,
): McpHubImageEdits {
  switch (action.type) {
    case "addVendor": {
      const name = vendorName(edits.vendors, action.api);
      return {
        ...edits,
        vendors: [
          ...edits.vendors,
          { name, api: action.api, baseUrl: "", keyStored: false, apiKey: KEEP, headers: [] },
        ],
        defaultVendor: edits.vendors.length === 0 ? name : edits.defaultVendor,
      };
    }
    case "removeVendor":
      return {
        ...edits,
        vendors: edits.vendors.filter((vendor) => vendor.name !== action.vendor),
        defaultVendor: edits.defaultVendor === action.vendor ? "" : edits.defaultVendor,
      };
    case "setVendorApi":
      return updateVendor(edits, action.vendor, (vendor) => ({ ...vendor, api: action.api }));
    case "setVendorBaseUrl":
      return updateVendor(edits, action.vendor, (vendor) => ({ ...vendor, baseUrl: action.value }));
    case "setVendorKey":
      return updateVendor(edits, action.vendor, (vendor) => ({
        ...vendor,
        apiKey: secretEdit(action.value),
      }));
    case "clearVendorKey":
      return updateVendor(edits, action.vendor, (vendor) => ({
        ...vendor,
        apiKey: { action: "clear", value: "" },
      }));
    case "keepVendorKey":
      return updateVendor(edits, action.vendor, (vendor) => ({ ...vendor, apiKey: KEEP }));
    case "setDefaultVendor":
      return edits.vendors.some((vendor) => vendor.name === action.vendor)
        ? { ...edits, defaultVendor: action.vendor }
        : edits;
    case "setModel":
      return { ...edits, model: action.value };
    case "setResolution":
      return { ...edits, resolution: action.value };
    case "setOutputDir":
      return { ...edits, outputDir: action.value };
    case "setVideoApi":
      return { ...edits, video: { ...edits.video, api: action.api } };
    case "setVideoBaseUrl":
      return { ...edits, video: { ...edits.video, baseUrl: action.value } };
    case "setVideoKey":
      return { ...edits, video: { ...edits.video, apiKey: secretEdit(action.value) } };
    case "clearVideoKey":
      return { ...edits, video: { ...edits.video, apiKey: { action: "clear", value: "" } } };
    case "keepVideoKey":
      return { ...edits, video: { ...edits.video, apiKey: KEEP } };
    case "setVideoModel":
      return { ...edits, video: { ...edits.video, model: action.value } };
    case "setVideoOutputDir":
      return { ...edits, video: { ...edits.video, outputDir: action.value } };
    case "addHeader": {
      const header = { id: String(edits.nextHeaderId), name: "", stored: false, value: "" };
      return {
        ...updateHeaders(edits, action.owner, (headers) => [...headers, header]),
        nextHeaderId: edits.nextHeaderId + 1,
      };
    }
    case "removeHeader":
      return updateHeaders(edits, action.owner, (headers) =>
        headers.filter((header) => header.id !== action.id),
      );
    case "setHeaderName":
      return updateHeader(edits, action.owner, action.id, (header) =>
        header.stored ? header : { ...header, name: action.name },
      );
    case "setHeaderValue":
      return updateHeader(edits, action.owner, action.id, (header) => ({
        ...header,
        value: action.value,
      }));
  }
}

function headerRows(headers: readonly HeaderEdit[]): McpHubHeaderRow[] {
  return headers.map((header, index) => {
    const name = header.name.trim();
    const duplicate = headers
      .slice(0, index)
      .some((other) => other.name.trim().toLowerCase() === name.toLowerCase());
    let nameError: McpHubImageFieldError | null = null;
    if (!name) {
      nameError = "required";
    } else if (!HEADER_NAME.test(name)) {
      nameError = "invalidHeaderName";
    } else if (duplicate) {
      nameError = "duplicateHeader";
    }
    return {
      ...header,
      nameError,
      valueError: !header.stored && header.value === "" ? "required" : null,
    };
  });
}

function optionalUrlError(value: string): McpHubImageFieldError | null {
  const trimmed = value.trim();
  return trimmed ? urlError(trimmed, false) : null;
}

function outputDirError(value: string): McpHubImageFieldError | null {
  const trimmed = value.trim();
  return trimmed && !isAbsolutePath(trimmed) ? "notAbsolute" : null;
}

function secretField(stored: boolean, edit: SecretEdit): McpHubImageSecretField {
  return { stored, action: edit.action, value: edit.value };
}

function rowsValid(headers: readonly McpHubHeaderRow[]): boolean {
  return headers.every((header) => header.nameError === null && header.valueError === null);
}

export function deriveImageSection(edits: McpHubImageEdits): McpHubImageSection {
  const vendors = edits.vendors.map((vendor) => ({
    vendor: vendor.name,
    api: vendor.api,
    baseUrl: vendor.baseUrl,
    baseUrlError: optionalUrlError(vendor.baseUrl),
    apiKey: secretField(vendor.keyStored, vendor.apiKey),
    headers: headerRows(vendor.headers),
  }));
  const defaultVendorError: McpHubImageFieldError | null =
    vendors.length > 0 && !edits.defaultVendor ? "required" : null;
  const modelError: McpHubImageFieldError | null =
    edits.defaultVendor && !edits.model.trim() ? "required" : null;
  const video = edits.video;
  const videoOn = video.api !== "";
  const videoSection: McpHubVideoSection = {
    api: video.api,
    baseUrl: video.baseUrl,
    baseUrlError: videoOn ? optionalUrlError(video.baseUrl) : null,
    apiKey: secretField(video.keyStored, video.apiKey),
    model: video.model,
    modelError: videoOn && !video.model.trim() ? "required" : null,
    outputDir: video.outputDir,
    outputDirError: videoOn ? outputDirError(video.outputDir) : null,
    headers: headerRows(video.headers),
  };
  const section = {
    vendors,
    defaultVendor: edits.defaultVendor,
    defaultVendorError,
    model: edits.model,
    modelError,
    resolution: edits.resolution,
    outputDir: edits.outputDir,
    outputDirError: outputDirError(edits.outputDir),
    video: videoSection,
  };
  const valid =
    section.defaultVendorError === null &&
    section.modelError === null &&
    section.outputDirError === null &&
    vendors.every((row) => row.baseUrlError === null && rowsValid(row.headers)) &&
    videoSection.baseUrlError === null &&
    videoSection.modelError === null &&
    videoSection.outputDirError === null &&
    (!videoOn || rowsValid(videoSection.headers));
  return { ...section, valid };
}

function headerIntents(headers: readonly HeaderEdit[]): Record<string, McpHubSecretIntent> {
  const intents: Record<string, McpHubSecretIntent> = {};
  for (const header of headers) {
    intents[header.name.trim()] =
      header.value === "" ? { action: "keep" } : { action: "replace", value: header.value };
  }
  return intents;
}

// A key the daemon doesn't hold for this vendor is cleared rather than kept, so a vendor added
// under a removed vendor's name starts without the old key.
function keyIntent(stored: boolean, edit: SecretEdit): McpHubSecretIntent {
  if (edit.action === "replace") {
    return { action: "replace", value: edit.value.trim() };
  }
  return { action: stored ? edit.action : "clear" };
}

type ImageSave = NonNullable<McpHubImageUpdate["image"]>;
type VideoSave = NonNullable<McpHubImageUpdate["video"]>;

function imageSave(edits: McpHubImageEdits): ImageSave {
  const vendors: ImageSave["vendors"] = {};
  for (const vendor of edits.vendors) {
    vendors[vendor.name] = {
      api: vendor.api,
      baseUrl: vendor.baseUrl.trim(),
      apiKey: keyIntent(vendor.keyStored, vendor.apiKey),
      headers: headerIntents(vendor.headers),
    };
  }
  return {
    default: {
      vendor: edits.defaultVendor,
      model: edits.model.trim(),
      resolution: edits.resolution,
    },
    outputDir: edits.outputDir.trim(),
    vendors,
  };
}

function videoSave(video: VideoEdit): VideoSave {
  if (video.api === "") {
    return {
      api: "",
      baseUrl: "",
      apiKey: { action: "clear" },
      model: "",
      outputDir: "",
      headers: {},
    };
  }
  return {
    api: video.api,
    baseUrl: video.baseUrl.trim(),
    apiKey: keyIntent(video.keyStored, video.apiKey),
    model: video.model.trim(),
    outputDir: video.outputDir.trim(),
    headers: headerIntents(video.headers),
  };
}

// The image and video parts of a save: each only when it differs from what the daemon holds.
export function imageUpdate(
  edits: McpHubImageEdits,
  baseline: McpHubImageEdits,
): McpHubImageUpdate {
  const update: McpHubImageUpdate = {};
  const image = imageSave(edits);
  if (JSON.stringify(image) !== JSON.stringify(imageSave(baseline))) {
    update.image = image;
  }
  const video = videoSave(edits.video);
  if (JSON.stringify(video) !== JSON.stringify(videoSave(baseline.video))) {
    update.video = video;
  }
  return update;
}
