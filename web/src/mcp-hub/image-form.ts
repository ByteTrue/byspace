import type {
  McpHubConfigSetRequest,
  McpHubImageApi,
  McpHubImageResolution,
  McpHubImageSettings,
  McpHubSecretIntent,
  McpHubVideoApi,
  McpHubVideoSettings,
} from "@/protocol/mcp-hub/rpc-schemas";
import {
  headerEditsFrom,
  headerIntents,
  headerRows,
  newHeaderEdit,
  removeHeader,
  setHeaderName,
  setHeaderValue,
  type McpHubHeaderEdit,
  type McpHubHeaderRow,
} from "./headers";
import { mcpHubUrlError } from "./url";

// The Image section of the MCP Hub settings form: image vendors with the default vendor, model and
// resolution, and the video vendor. The settings form model holds these edits and applies the
// actions below; this module owns their meaning, validation and the save they produce.

export type McpHubImageFieldError = "invalidUrl" | "required" | "notAbsolute";

export interface McpHubImageSecretField {
  stored: boolean;
  action: McpHubSecretIntent["action"];
  value: string;
}

export interface McpHubImageVendorRow {
  vendor: string;
  api: McpHubImageApi;
  // The vendor's place among the vendors on the same protocol, or null when it is the only one.
  // The page titles a vendor by its protocol, so this tells two of them apart.
  ordinal: number | null;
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

type ImageVendorAction =
  | { type: "addVendor"; api: McpHubImageApi }
  | { type: "removeVendor"; vendor: string }
  | { type: "setVendorApi"; vendor: string; api: McpHubImageApi }
  | { type: "setVendorBaseUrl"; vendor: string; value: string }
  | { type: "setVendorKey"; vendor: string; value: string }
  | { type: "clearVendorKey"; vendor: string }
  | { type: "keepVendorKey"; vendor: string };

type ImageDefaultsAction =
  | { type: "setDefaultVendor"; vendor: string }
  | { type: "setModel"; value: string }
  // The user left a model field; from now on a missing model shows as an error.
  | { type: "touchModel" }
  | { type: "setResolution"; value: McpHubImageResolution }
  | { type: "setOutputDir"; value: string };

type VideoAction =
  | { type: "setVideoApi"; api: McpHubVideoApi | "" }
  | { type: "setVideoBaseUrl"; value: string }
  | { type: "setVideoKey"; value: string }
  | { type: "clearVideoKey" }
  | { type: "keepVideoKey" }
  | { type: "setVideoModel"; value: string }
  | { type: "touchVideoModel" }
  | { type: "setVideoOutputDir"; value: string };

type HeaderAction =
  | { type: "addHeader"; owner: McpHubHeaderOwner }
  | { type: "removeHeader"; owner: McpHubHeaderOwner; id: string }
  | { type: "setHeaderName"; owner: McpHubHeaderOwner; id: string; name: string }
  | { type: "setHeaderValue"; owner: McpHubHeaderOwner; id: string; value: string };

export type McpHubImageAction =
  | ImageVendorAction
  | ImageDefaultsAction
  | VideoAction
  | HeaderAction;

export type McpHubImageUpdate = Pick<McpHubConfigSetRequest, "image" | "video">;

interface SecretEdit {
  action: McpHubSecretIntent["action"];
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
  headers: McpHubHeaderEdit[];
}

interface VideoEdit {
  api: McpHubVideoApi | "";
  baseUrl: string;
  keyStored: boolean;
  apiKey: SecretEdit;
  model: string;
  modelTouched: boolean;
  outputDir: string;
  headers: McpHubHeaderEdit[];
}

export interface McpHubImageEdits {
  vendors: VendorEdit[];
  defaultVendor: string;
  model: string;
  // Whether the user has been in the model field; a missing model is only shown as an error then.
  modelTouched: boolean;
  resolution: McpHubImageResolution;
  outputDir: string;
  video: VideoEdit;
}

const KEEP: SecretEdit = { action: "keep", value: "" };
const CLEAR: SecretEdit = { action: "clear", value: "" };

export function imageEditsFrom(
  image: McpHubImageSettings,
  video: McpHubVideoSettings,
): McpHubImageEdits {
  const vendors = Object.entries(image.vendors).map(([name, vendor]) => ({
    name,
    api: vendor.api,
    baseUrl: vendor.baseUrl,
    keyStored: vendor.apiKey.set,
    apiKey: KEEP,
    headers: headerEditsFrom(vendor.headers),
  }));
  return {
    vendors,
    defaultVendor: image.default.vendor,
    model: image.default.model,
    modelTouched: false,
    resolution: image.default.resolution,
    outputDir: image.outputDir,
    video: {
      api: video.api,
      baseUrl: video.baseUrl,
      keyStored: video.apiKey.set,
      apiKey: KEEP,
      model: video.model,
      modelTouched: false,
      outputDir: video.outputDir,
      headers: headerEditsFrom(video.headers),
    },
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

function updateVideo(edits: McpHubImageEdits, change: Partial<VideoEdit>): McpHubImageEdits {
  return { ...edits, video: { ...edits.video, ...change } };
}

function updateHeaders(
  edits: McpHubImageEdits,
  owner: McpHubHeaderOwner,
  change: (headers: McpHubHeaderEdit[]) => McpHubHeaderEdit[],
): McpHubImageEdits {
  if (owner.kind === "video") {
    return { ...edits, video: { ...edits.video, headers: change(edits.video.headers) } };
  }
  return updateVendor(edits, owner.vendor, (vendor) => ({
    ...vendor,
    headers: change(vendor.headers),
  }));
}

function addVendor(edits: McpHubImageEdits, api: McpHubImageApi): McpHubImageEdits {
  const name = vendorName(edits.vendors, api);
  return {
    ...edits,
    vendors: [
      ...edits.vendors,
      { name, api, baseUrl: "", keyStored: false, apiKey: KEEP, headers: [] },
    ],
    defaultVendor: edits.vendors.length === 0 ? name : edits.defaultVendor,
  };
}

function removeVendor(edits: McpHubImageEdits, name: string): McpHubImageEdits {
  return {
    ...edits,
    vendors: edits.vendors.filter((vendor) => vendor.name !== name),
    defaultVendor: edits.defaultVendor === name ? "" : edits.defaultVendor,
  };
}

function setDefaultVendor(edits: McpHubImageEdits, name: string): McpHubImageEdits {
  return edits.vendors.some((vendor) => vendor.name === name)
    ? { ...edits, defaultVendor: name }
    : edits;
}

// Each switch handles one group of actions and hands the rest to the next, so the compiler checks
// that every action is handled somewhere.
export function applyImageAction(
  edits: McpHubImageEdits,
  action: McpHubImageAction,
): McpHubImageEdits {
  switch (action.type) {
    case "addVendor":
      return addVendor(edits, action.api);
    case "removeVendor":
      return removeVendor(edits, action.vendor);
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
      return updateVendor(edits, action.vendor, (vendor) => ({ ...vendor, apiKey: CLEAR }));
    case "keepVendorKey":
      return updateVendor(edits, action.vendor, (vendor) => ({ ...vendor, apiKey: KEEP }));
    default:
      return applyDefaultsAction(edits, action);
  }
}

function applyDefaultsAction(
  edits: McpHubImageEdits,
  action: ImageDefaultsAction | VideoAction | HeaderAction,
): McpHubImageEdits {
  switch (action.type) {
    case "setDefaultVendor":
      return setDefaultVendor(edits, action.vendor);
    case "setModel":
      return { ...edits, model: action.value, modelTouched: true };
    case "touchModel":
      return edits.modelTouched ? edits : { ...edits, modelTouched: true };
    case "setResolution":
      return { ...edits, resolution: action.value };
    case "setOutputDir":
      return { ...edits, outputDir: action.value };
    default:
      return applyVideoAction(edits, action);
  }
}

function applyVideoAction(
  edits: McpHubImageEdits,
  action: VideoAction | HeaderAction,
): McpHubImageEdits {
  switch (action.type) {
    case "setVideoApi":
      return updateVideo(edits, { api: action.api });
    case "setVideoBaseUrl":
      return updateVideo(edits, { baseUrl: action.value });
    case "setVideoKey":
      return updateVideo(edits, { apiKey: secretEdit(action.value) });
    case "clearVideoKey":
      return updateVideo(edits, { apiKey: CLEAR });
    case "keepVideoKey":
      return updateVideo(edits, { apiKey: KEEP });
    case "setVideoModel":
      return updateVideo(edits, { model: action.value, modelTouched: true });
    case "touchVideoModel":
      return edits.video.modelTouched ? edits : updateVideo(edits, { modelTouched: true });
    case "setVideoOutputDir":
      return updateVideo(edits, { outputDir: action.value });
    default:
      return applyHeaderAction(edits, action);
  }
}

function applyHeaderAction(edits: McpHubImageEdits, action: HeaderAction): McpHubImageEdits {
  switch (action.type) {
    case "addHeader":
      return updateHeaders(edits, action.owner, (headers) => [...headers, newHeaderEdit()]);
    case "removeHeader":
      return updateHeaders(edits, action.owner, (headers) => removeHeader(headers, action.id));
    case "setHeaderName":
      return updateHeaders(edits, action.owner, (headers) =>
        setHeaderName(headers, action.id, action.name),
      );
    case "setHeaderValue":
      return updateHeaders(edits, action.owner, (headers) =>
        setHeaderValue(headers, action.id, action.value),
      );
  }
}

function optionalUrlError(value: string): McpHubImageFieldError | null {
  const trimmed = value.trim();
  return trimmed ? mcpHubUrlError(trimmed, false) : null;
}

// The daemon's host decides which paths are absolute, and a remote client can't tell which OS
// that is, so this accepts a POSIX path as well as a Windows drive or UNC path. The daemon has the
// last word.
function isAbsolutePath(value: string): boolean {
  return value.startsWith("/") || /^[A-Za-z]:[\\/]/.test(value) || value.startsWith("\\\\");
}

function outputDirError(value: string): McpHubImageFieldError | null {
  const trimmed = value.trim();
  return trimmed && !isAbsolutePath(trimmed) ? "notAbsolute" : null;
}

function secretField(stored: boolean, edit: SecretEdit): McpHubImageSecretField {
  return { stored, action: edit.action, value: edit.value };
}

function rowsValid(headers: readonly McpHubHeaderRow[]): boolean {
  return headers.every((header) => header.error === null);
}

function protocolOrdinal(vendors: readonly VendorEdit[], vendor: VendorEdit): number | null {
  const peers = vendors.filter((peer) => peer.api === vendor.api);
  return peers.length < 2 ? null : peers.indexOf(vendor) + 1;
}

export function deriveImageSection(edits: McpHubImageEdits): McpHubImageSection {
  const vendors = edits.vendors.map((vendor) => ({
    vendor: vendor.name,
    api: vendor.api,
    ordinal: protocolOrdinal(edits.vendors, vendor),
    baseUrl: vendor.baseUrl,
    baseUrlError: optionalUrlError(vendor.baseUrl),
    apiKey: secretField(vendor.keyStored, vendor.apiKey),
    headers: headerRows(vendor.headers),
  }));
  const defaultVendorError: McpHubImageFieldError | null =
    vendors.length > 0 && !edits.defaultVendor ? "required" : null;
  const modelMissing = edits.defaultVendor !== "" && !edits.model.trim();
  const video = edits.video;
  const videoOn = video.api !== "";
  const videoModelMissing = videoOn && !video.model.trim();
  const videoSection: McpHubVideoSection = {
    api: video.api,
    baseUrl: video.baseUrl,
    baseUrlError: videoOn ? optionalUrlError(video.baseUrl) : null,
    apiKey: secretField(video.keyStored, video.apiKey),
    model: video.model,
    modelError: videoModelMissing && video.modelTouched ? "required" : null,
    outputDir: video.outputDir,
    outputDirError: videoOn ? outputDirError(video.outputDir) : null,
    headers: headerRows(video.headers),
  };
  const section: Omit<McpHubImageSection, "valid"> = {
    vendors,
    defaultVendor: edits.defaultVendor,
    defaultVendorError,
    model: edits.model,
    modelError: modelMissing && edits.modelTouched ? "required" : null,
    resolution: edits.resolution,
    outputDir: edits.outputDir,
    outputDirError: outputDirError(edits.outputDir),
    video: videoSection,
  };
  const valid =
    section.defaultVendorError === null &&
    !modelMissing &&
    section.outputDirError === null &&
    vendors.every((row) => row.baseUrlError === null && rowsValid(row.headers)) &&
    videoSection.baseUrlError === null &&
    !videoModelMissing &&
    videoSection.outputDirError === null &&
    (!videoOn || rowsValid(videoSection.headers));
  return { ...section, valid };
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
