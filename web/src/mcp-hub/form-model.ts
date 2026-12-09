import {
  MCP_HUB_WEB_VENDORS,
  type McpHubConfigPayload,
  type McpHubConfigResult,
  type McpHubConfigSetRequest,
  type McpHubErrorCode,
  type McpHubSecretIntent,
  type McpHubSettings,
  type McpHubWebVendor,
} from "@/protocol/mcp-hub/rpc-schemas";
import { mcpHubUrlError } from "./url";
import { newHeaderEdit, removeHeader, setHeaderName, setHeaderValue } from "./headers";
import {
  type McpHubVisionEdit,
  type McpHubVisionFormState,
  UNCONFIGURED_VISION,
  visionDirty,
  visionEditFrom,
  visionFormState,
  visionUpdate,
} from "./vision-form";
import {
  applyImageAction,
  deriveImageSection,
  emptyImageEdits,
  imageEditsFrom,
  imageUpdate,
  type McpHubImageAction,
  type McpHubImageEdits,
  type McpHubImageSection,
} from "./image-form";

// The MCP Hub settings form. Secrets are write-only: the daemon reports only whether each one is
// stored, and a save says per secret whether to keep, replace or clear it.

export type McpHubCapability = keyof McpHubSettings["capabilities"];

// Whether a vendor takes an API key: "none" rows have no key field, and an "optional" key only
// lifts the free tier's limits (You.com searches for free without one).
export type McpHubVendorKey = "required" | "optional" | "none";

function vendorKey(vendor: McpHubWebVendor): McpHubVendorKey {
  switch (vendor) {
    case "exa-free":
    case "bing":
    case "searxng":
      return "none";
    case "you":
      return "optional";
    default:
      return "required";
  }
}

// Why a load or save failed: the daemon's error code, or "unreachable" when the request got no
// answer. The page words each one; the detail stays in the daemon log or the browser console.
export type McpHubFailure = McpHubErrorCode | "unreachable";

export type McpHubFormLoad =
  | { status: "connecting" }
  | { status: "loading" }
  | { status: "loaded"; data: McpHubConfigResult }
  | { status: "failed"; failure: McpHubFailure };

export type McpHubFormLoadState =
  | { status: "connecting" }
  | { status: "loading" }
  | { status: "loaded" }
  | { status: "failed"; failure: McpHubFailure };

// Maps the host connection and the config fetch onto the form's load state: a fetch can't have
// answered while the host is still connecting.
export function mcpHubFormLoad(input: {
  connected: boolean;
  data: McpHubConfigPayload | undefined;
  error: Error | null;
}): McpHubFormLoad {
  if (input.data?.status === "ok") {
    return { status: "loaded", data: input.data };
  }
  if (input.data?.status === "error") {
    return { status: "failed", failure: input.data.error };
  }
  if (!input.connected) {
    return { status: "connecting" };
  }
  if (input.error) {
    return { status: "failed", failure: "unreachable" };
  }
  return { status: "loading" };
}

export interface McpHubSecretField {
  // Whether the daemon holds a value. The value itself never reaches the client.
  stored: boolean;
  action: McpHubSecretIntent["action"];
  // What the user typed; only meaningful while action is "replace".
  value: string;
}

export type McpHubFieldError = "invalidUrl" | "required";

export interface McpHubVendorRow {
  vendor: McpHubWebVendor;
  key: McpHubVendorKey;
  apiKey: McpHubSecretField;
  baseUrl: string;
  baseUrlError: McpHubFieldError | null;
}

export interface McpHubFormState {
  load: McpHubFormLoadState;
  capabilities: McpHubSettings["capabilities"];
  chain: McpHubVendorRow[];
  availableVendors: McpHubWebVendor[];
  proxy: McpHubSecretField;
  proxyError: McpHubFieldError | null;
  vision: McpHubVisionFormState;
  connectEntry: string | null;
  setupPrompts: McpHubConfigResult["setupPrompts"] | null;
  dirty: boolean;
  canSave: boolean;
  saving: boolean;
  saveError: McpHubFailure | null;
  // A save changed the capabilities, so the agent's copy of the entry is out of date.
  recopyNeeded: boolean;
  // The Image section: checked and saved only while Image is on.
  image: McpHubImageSection;
}

export type McpHubFormUpdate = Omit<McpHubConfigSetRequest, "type" | "requestId">;

export interface McpHubFormModel {
  getState: () => McpHubFormState;
  subscribe: (listener: () => void) => () => void;
  close: () => void;
  applyLoad: (load: McpHubFormLoad) => void;
  setCapability: (capability: McpHubCapability, enabled: boolean) => void;
  addVendor: (vendor: McpHubWebVendor) => void;
  removeVendor: (vendor: McpHubWebVendor) => void;
  // Takes the chain in a new order; anything but a permutation of the chain is ignored.
  reorderVendors: (vendors: readonly McpHubWebVendor[]) => void;
  setVendorKey: (vendor: McpHubWebVendor, value: string) => void;
  clearVendorKey: (vendor: McpHubWebVendor) => void;
  keepVendorKey: (vendor: McpHubWebVendor) => void;
  setVendorBaseUrl: (vendor: McpHubWebVendor, value: string) => void;
  setProxy: (value: string) => void;
  clearProxy: () => void;
  keepProxy: () => void;
  setVisionApi: (api: McpHubVisionEdit["api"]) => void;
  setVisionBaseUrl: (value: string) => void;
  setVisionModel: (value: string) => void;
  // The user left the model field; from now on a missing model shows as an error.
  touchVisionModel: () => void;
  setVisionKey: (value: string) => void;
  clearVisionKey: () => void;
  keepVisionKey: () => void;
  addVisionHeader: () => void;
  setVisionHeaderName: (id: string, name: string) => void;
  setVisionHeaderValue: (id: string, value: string) => void;
  removeVisionHeader: (id: string) => void;
  discard: () => void;
  // Returns the update to send, or null when there is nothing to save; marks the form saving.
  startSave: () => McpHubFormUpdate | null;
  applySaved: (payload: McpHubConfigPayload) => void;
  applySaveFailed: (failure: McpHubFailure) => void;
  markEntryCopied: () => void;
  editImage: (action: McpHubImageAction) => void;
}

interface SecretEdit {
  action: McpHubSecretIntent["action"];
  value: string;
}

interface Edits {
  capabilities: McpHubSettings["capabilities"];
  vendors: McpHubWebVendor[];
  baseUrls: Record<string, string>;
  apiKeys: Record<string, SecretEdit>;
  proxy: SecretEdit;
  vision: McpHubVisionEdit;
  image: McpHubImageEdits;
}

const KEEP: SecretEdit = { action: "keep", value: "" };

function editsFrom(settings: McpHubSettings): Edits {
  return {
    capabilities: { ...settings.capabilities },
    vendors: [...settings.web.vendors],
    baseUrls: { ...settings.web.baseUrls },
    apiKeys: {},
    proxy: KEEP,
    vision: visionEditFrom(settings.vision),
    image: imageEditsFrom(settings.image, settings.video),
  };
}

function savedBaseUrls(baseUrls: Record<string, string>): Record<string, string> {
  const saved: Record<string, string> = {};
  for (const [vendor, baseUrl] of Object.entries(baseUrls)) {
    const trimmed = baseUrl.trim();
    if (trimmed) {
      saved[vendor] = trimmed;
    }
  }
  return saved;
}

function sameRecord(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((key) => a[key] === b[key]);
}

function baseUrlError(vendor: string, baseUrl: string): McpHubFieldError | null {
  const trimmed = baseUrl.trim();
  if (!trimmed) {
    return vendor === "searxng" ? "required" : null;
  }
  return mcpHubUrlError(trimmed, false);
}

function secretIntent(edit: SecretEdit): McpHubSecretIntent {
  if (edit.action === "replace") {
    return { action: "replace", value: edit.value };
  }
  return { action: edit.action };
}

function secretEdit(value: string): SecretEdit {
  return value === "" ? KEEP : { action: "replace", value };
}

// A save that changed the capabilities leaves the agent's copy of the entry out of date.
function capabilitiesChanged(
  before: McpHubSettings["capabilities"],
  after: McpHubSettings["capabilities"],
): boolean {
  return (
    before.vision !== after.vision ||
    before.image !== after.image ||
    before.webSearch !== after.webSearch
  );
}

function imageSectionOf(current: Edits | null): McpHubImageSection {
  return deriveImageSection(current?.image ?? emptyImageEdits());
}

// The Image section only blocks a save while Image is on; while it is off it is neither shown
// nor sent.
function imageSectionValid(current: Edits | null, image: McpHubImageSection): boolean {
  return !current?.capabilities.image || image.valid;
}

export function openMcpHubForm(): McpHubFormModel {
  const listeners = new Set<() => void>();
  let closed = false;
  let load: McpHubFormLoadState = { status: "connecting" };
  let baseline: McpHubSettings | null = null;
  let edits: Edits | null = null;
  let connectEntry: string | null = null;
  let setupPrompts: McpHubConfigResult["setupPrompts"] | null = null;
  let saving = false;
  let saveError: McpHubFailure | null = null;
  let recopyNeeded = false;
  let state = derive();

  // The image and video parts of a save; empty while Image is off or nothing there changed.
  function imageChanges(): ReturnType<typeof imageUpdate> {
    if (!baseline || !edits?.capabilities.image) {
      return {};
    }
    return imageUpdate(edits.image, imageEditsFrom(baseline.image, baseline.video));
  }

  function isDirty(): boolean {
    if (!baseline || !edits) {
      return false;
    }
    const caps = edits.capabilities;
    const base = baseline.capabilities;
    return (
      caps.vision !== base.vision ||
      caps.image !== base.image ||
      caps.webSearch !== base.webSearch ||
      edits.vendors.join("\n") !== baseline.web.vendors.join("\n") ||
      !sameRecord(savedBaseUrls(edits.baseUrls), savedBaseUrls(baseline.web.baseUrls)) ||
      edits.proxy.action !== "keep" ||
      Object.values(edits.apiKeys).some((edit) => edit.action !== "keep") ||
      visionDirty(baseline.vision, edits.vision) ||
      Object.keys(imageChanges()).length > 0
    );
  }

  function derive(): McpHubFormState {
    const settings = baseline;
    const current = edits;
    const chain: McpHubVendorRow[] =
      settings && current
        ? current.vendors.map((vendor) => {
            const edit = current.apiKeys[vendor] ?? KEEP;
            const baseUrl = current.baseUrls[vendor] ?? "";
            return {
              vendor,
              key: vendorKey(vendor),
              apiKey: {
                stored: settings.web.apiKeys[vendor]?.set ?? false,
                action: edit.action,
                value: edit.value,
              },
              baseUrl,
              baseUrlError: baseUrlError(vendor, baseUrl),
            };
          })
        : [];
    const proxyEdit = current?.proxy ?? KEEP;
    const proxyError =
      proxyEdit.action === "replace" ? mcpHubUrlError(proxyEdit.value.trim(), true) : null;
    const vision = visionFormState(
      settings?.vision ?? UNCONFIGURED_VISION,
      current?.vision ?? visionEditFrom(UNCONFIGURED_VISION),
    );
    const dirty = isDirty();
    const image = imageSectionOf(current);
    const valid =
      proxyError === null &&
      chain.every((row) => row.baseUrlError === null) &&
      vision.valid &&
      imageSectionValid(current, image);
    return {
      load,
      capabilities: current
        ? { ...current.capabilities }
        : { vision: false, image: false, webSearch: false },
      chain,
      availableVendors: MCP_HUB_WEB_VENDORS.filter((vendor) => !current?.vendors.includes(vendor)),
      proxy: {
        stored: settings?.web.proxy.set ?? false,
        action: proxyEdit.action,
        value: proxyEdit.value,
      },
      proxyError,
      vision,
      connectEntry,
      setupPrompts,
      dirty,
      canSave: load.status === "loaded" && dirty && valid && !saving,
      saving,
      saveError,
      recopyNeeded,
      image,
    };
  }

  function publish(): void {
    if (closed) {
      return;
    }
    state = derive();
    for (const listener of listeners) {
      listener();
    }
  }

  function seed(payload: McpHubConfigResult): void {
    baseline = payload.config;
    edits = editsFrom(payload.config);
    connectEntry = payload.connectEntry;
    setupPrompts = payload.setupPrompts;
  }

  // Every user edit goes through here: it clears a stale save error and republishes.
  function applyEdit(change: (current: Edits) => Edits): void {
    if (closed || !edits || saving) {
      return;
    }
    edits = change(edits);
    saveError = null;
    publish();
  }

  function editVision(change: (vision: McpHubVisionEdit) => McpHubVisionEdit): void {
    applyEdit((current) => ({ ...current, vision: change(current.vision) }));
  }

  function setApiKey(vendor: McpHubWebVendor, next: SecretEdit): void {
    applyEdit((current) => ({ ...current, apiKeys: { ...current.apiKeys, [vendor]: next } }));
  }

  return {
    getState: () => state,
    subscribe(listener) {
      if (closed) {
        return () => {};
      }
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    close() {
      closed = true;
      listeners.clear();
    },
    applyLoad(next) {
      if (closed) {
        return;
      }
      if (next.status !== "loaded") {
        // Once the form has a configuration, a refetch or a dropped connection must not take it
        // away from under the user's edits.
        if (load.status !== "loaded") {
          load = next;
          publish();
        }
        return;
      }
      if (load.status !== "loaded" || (!isDirty() && !saving)) {
        seed(next.data);
      }
      load = { status: "loaded" };
      publish();
    },
    setCapability(capability, enabled) {
      applyEdit((current) => ({
        ...current,
        capabilities: { ...current.capabilities, [capability]: enabled },
      }));
    },
    addVendor(vendor) {
      applyEdit((current) =>
        current.vendors.includes(vendor)
          ? current
          : { ...current, vendors: [...current.vendors, vendor] },
      );
    },
    removeVendor(vendor) {
      applyEdit((current) => {
        const apiKeys = { ...current.apiKeys };
        delete apiKeys[vendor];
        return {
          ...current,
          vendors: current.vendors.filter((entry) => entry !== vendor),
          apiKeys,
        };
      });
    },
    reorderVendors(vendors) {
      applyEdit((current) => {
        const permutation =
          vendors.length === current.vendors.length &&
          new Set(vendors).size === vendors.length &&
          vendors.every((vendor) => current.vendors.includes(vendor));
        return permutation ? { ...current, vendors: [...vendors] } : current;
      });
    },
    setVendorKey(vendor, value) {
      setApiKey(vendor, secretEdit(value));
    },
    clearVendorKey(vendor) {
      setApiKey(vendor, { action: "clear", value: "" });
    },
    keepVendorKey(vendor) {
      setApiKey(vendor, KEEP);
    },
    setVendorBaseUrl(vendor, value) {
      applyEdit((current) => ({ ...current, baseUrls: { ...current.baseUrls, [vendor]: value } }));
    },
    setProxy(value) {
      applyEdit((current) => ({ ...current, proxy: secretEdit(value) }));
    },
    clearProxy() {
      applyEdit((current) => ({ ...current, proxy: { action: "clear", value: "" } }));
    },
    keepProxy() {
      applyEdit((current) => ({ ...current, proxy: KEEP }));
    },
    setVisionApi(api) {
      editVision((vision) => ({ ...vision, api }));
    },
    setVisionBaseUrl(baseUrl) {
      editVision((vision) => ({ ...vision, baseUrl }));
    },
    setVisionModel(model) {
      editVision((vision) => ({ ...vision, model, modelTouched: true }));
    },
    touchVisionModel() {
      if (edits?.vision.modelTouched) {
        return;
      }
      editVision((vision) => ({ ...vision, modelTouched: true }));
    },
    setVisionKey(value) {
      editVision((vision) => ({ ...vision, apiKey: secretEdit(value) }));
    },
    clearVisionKey() {
      editVision((vision) => ({ ...vision, apiKey: { action: "clear", value: "" } }));
    },
    keepVisionKey() {
      editVision((vision) => ({ ...vision, apiKey: KEEP }));
    },
    addVisionHeader() {
      editVision((vision) => ({ ...vision, headers: [...vision.headers, newHeaderEdit()] }));
    },
    setVisionHeaderName(id, name) {
      editVision((vision) => ({ ...vision, headers: setHeaderName(vision.headers, id, name) }));
    },
    setVisionHeaderValue(id, value) {
      editVision((vision) => ({ ...vision, headers: setHeaderValue(vision.headers, id, value) }));
    },
    removeVisionHeader(id) {
      editVision((vision) => ({ ...vision, headers: removeHeader(vision.headers, id) }));
    },
    discard() {
      if (closed || !baseline || saving) {
        return;
      }
      edits = editsFrom(baseline);
      saveError = null;
      publish();
    },
    startSave() {
      if (closed || !edits || !state.canSave) {
        return null;
      }
      const apiKeys: Record<string, McpHubSecretIntent> = {};
      for (const [vendor, keyEdit] of Object.entries(edits.apiKeys)) {
        if (keyEdit.action !== "keep") {
          apiKeys[vendor] = secretIntent(keyEdit);
        }
      }
      const update: McpHubFormUpdate = {
        capabilities: { ...edits.capabilities },
        web: {
          vendors: [...edits.vendors],
          apiKeys,
          baseUrls: savedBaseUrls(edits.baseUrls),
          proxy: secretIntent(
            edits.proxy.action === "replace"
              ? { action: "replace", value: edits.proxy.value.trim() }
              : edits.proxy,
          ),
        },
        ...imageChanges(),
      };
      if (baseline && visionDirty(baseline.vision, edits.vision)) {
        update.vision = visionUpdate(edits.vision);
      }
      saving = true;
      saveError = null;
      publish();
      return update;
    },
    applySaved(payload) {
      if (closed) {
        return;
      }
      saving = false;
      if (payload.status === "error") {
        saveError = payload.error;
        publish();
        return;
      }
      if (baseline && capabilitiesChanged(baseline.capabilities, payload.config.capabilities)) {
        recopyNeeded = true;
      }
      seed(payload);
      saveError = null;
      load = { status: "loaded" };
      publish();
    },
    applySaveFailed(failure) {
      if (closed) {
        return;
      }
      saving = false;
      saveError = failure;
      publish();
    },
    markEntryCopied() {
      if (closed || !recopyNeeded) {
        return;
      }
      recopyNeeded = false;
      publish();
    },
    editImage(action) {
      applyEdit((current) => ({ ...current, image: applyImageAction(current.image, action) }));
    },
  };
}
