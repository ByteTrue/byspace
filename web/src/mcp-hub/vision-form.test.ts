import { describe, expect, it } from "vitest";
import {
  MCP_HUB_VISION_APIS,
  type McpHubConfigResult,
  type McpHubVisionSettings,
} from "@/protocol/mcp-hub/rpc-schemas";
import { openMcpHubForm } from "./form-model";

const UNCONFIGURED: McpHubVisionSettings = {
  api: "",
  baseUrl: "",
  model: "",
  apiKey: { set: false },
  headers: {},
};

const CONFIGURED: McpHubVisionSettings = {
  api: "anthropic-messages",
  baseUrl: "https://vision.example.test/v1",
  model: "claude-vision",
  apiKey: { set: true },
  headers: { "X-Api-Key": { set: true } },
};

function payload(vision: McpHubVisionSettings, visionOn = true): McpHubConfigResult {
  return {
    status: "ok",
    requestId: "req",
    config: {
      capabilities: { vision: visionOn, image: false, webSearch: true },
      web: { vendors: ["exa-free"], apiKeys: {}, baseUrls: {}, proxy: { set: false } },
      vision,
      image: { default: { vendor: "", model: "", resolution: "auto" }, outputDir: "", vendors: {} },
      video: {
        api: "",
        baseUrl: "",
        apiKey: { set: false },
        model: "",
        outputDir: "",
        headers: {},
      },
    },
    connectEntry: "{}",
    setupPrompts: { en: "en", "zh-CN": "zh" },
  };
}

function loadedForm(vision: McpHubVisionSettings = CONFIGURED) {
  const form = openMcpHubForm();
  form.applyLoad({ status: "loaded", data: payload(vision) });
  return form;
}

describe("openMcpHubForm Vision", () => {
  it("shows the stored vendor with the key and headers reported only as set", () => {
    const vision = loadedForm().getState().vision;
    expect(vision.api).toBe("anthropic-messages");
    expect(vision.baseUrl).toBe("https://vision.example.test/v1");
    expect(vision.model).toBe("claude-vision");
    expect(vision.apiKey).toEqual({ stored: true, action: "keep", value: "" });
    expect(vision.headers).toEqual([
      expect.objectContaining({ name: "X-Api-Key", stored: true, value: "", error: null }),
    ]);
  });

  it("offers all four vision protocols", () => {
    expect(MCP_HUB_VISION_APIS).toEqual([
      "openai-completions",
      "openai-responses",
      "anthropic-messages",
      "google-generative-ai",
    ]);
  });

  it("leaves Vision out of a save that doesn't touch it", () => {
    const form = loadedForm();
    form.setCapability("webSearch", false);
    expect(form.startSave()?.vision).toBeUndefined();
  });

  it("sets Vision up from scratch and sends the whole section", () => {
    const form = loadedForm(UNCONFIGURED);
    form.setVisionApi("google-generative-ai");
    form.setVisionModel(" gemini-vision ");
    form.setVisionBaseUrl("https://gemini.example.test");
    form.setVisionKey("gm-key");
    expect(form.getState().dirty).toBe(true);

    expect(form.startSave()?.vision).toEqual({
      api: "google-generative-ai",
      baseUrl: "https://gemini.example.test",
      model: "gemini-vision",
      apiKey: { action: "replace", value: "gm-key" },
      headers: {},
    });
  });

  it("keeps, replaces and clears the stored key", () => {
    const form = loadedForm();
    form.setVisionModel("claude-vision-2");
    expect(form.startSave()?.vision?.apiKey).toEqual({ action: "keep" });

    const replacing = loadedForm();
    replacing.setVisionKey("sk-new");
    expect(replacing.getState().vision.apiKey).toEqual({
      stored: true,
      action: "replace",
      value: "sk-new",
    });
    replacing.setVisionKey("");
    expect(replacing.getState().dirty).toBe(false);

    const clearing = loadedForm();
    clearing.clearVisionKey();
    expect(clearing.getState().vision.apiKey.action).toBe("clear");
    expect(clearing.startSave()?.vision?.apiKey).toEqual({ action: "clear" });
  });

  it("is clean again when a field is set back to its stored value", () => {
    const form = loadedForm();
    form.setVisionModel("other");
    form.clearVisionKey();
    expect(form.getState().dirty).toBe(true);
    form.setVisionModel("claude-vision");
    form.keepVisionKey();
    expect(form.getState().dirty).toBe(false);
  });

  it("validates the base URL and asks for a model once a protocol is chosen", () => {
    const form = loadedForm(UNCONFIGURED);
    form.setVisionApi("openai-responses");
    // An untouched model field is incomplete but not yet wrong.
    expect(form.getState().vision.modelError).toBeNull();
    expect(form.getState().canSave).toBe(false);
    form.touchVisionModel();
    expect(form.getState().vision.modelError).toBe("required");

    form.setVisionModel("gpt-vision");
    form.setVisionBaseUrl("https://vision.example.test/?key=1");
    expect(form.getState().vision.baseUrlError).toBe("invalidUrl");
    expect(form.getState().canSave).toBe(false);

    form.setVisionBaseUrl("$VISION_BASE_URL");
    expect(form.getState().vision.baseUrlError).toBeNull();
    expect(form.getState().canSave).toBe(true);
  });

  it("discards Vision edits with the rest of the form", () => {
    const form = loadedForm();
    form.setVisionApi("openai-completions");
    form.addVisionHeader();
    form.discard();
    expect(form.getState().vision.api).toBe("anthropic-messages");
    expect(form.getState().vision.headers).toHaveLength(1);
    expect(form.getState().dirty).toBe(false);
  });
});

describe("openMcpHubForm Vision headers", () => {
  it("keeps a stored header's value and replaces it when one is typed", () => {
    const form = loadedForm();
    const [header] = form.getState().vision.headers;
    form.setVisionModel("m");
    expect(form.startSave()?.vision?.headers).toEqual({ "X-Api-Key": { action: "keep" } });

    const replacing = loadedForm();
    replacing.setVisionHeaderValue(header!.id, "new-secret");
    expect(replacing.getState().dirty).toBe(true);
    expect(replacing.startSave()?.vision?.headers).toEqual({
      "X-Api-Key": { action: "replace", value: "new-secret" },
    });
  });

  it("adds a header with a name and a value, and drops a removed one", () => {
    const form = loadedForm();
    const [stored] = form.getState().vision.headers;
    form.removeVisionHeader(stored!.id);
    form.addVisionHeader();
    const added = form.getState().vision.headers[0]!;
    expect(added).toEqual(expect.objectContaining({ name: "", stored: false, error: "required" }));
    expect(form.getState().canSave).toBe(false);

    form.setVisionHeaderName(added.id, " X-Title ");
    form.setVisionHeaderValue(added.id, "byspace");
    expect(form.getState().vision.headers[0]!.error).toBeNull();
    expect(form.startSave()?.vision?.headers).toEqual({
      "X-Title": { action: "replace", value: "byspace" },
    });
  });

  it("rejects an invalid or repeated header name", () => {
    const form = loadedForm();
    form.addVisionHeader();
    const added = form.getState().vision.headers[1]!;
    form.setVisionHeaderValue(added.id, "v");
    form.setVisionHeaderName(added.id, "Bad Name:");
    expect(form.getState().vision.headers[1]!.error).toBe("invalidHeaderName");

    form.setVisionHeaderName(added.id, "x-api-key");
    expect(form.getState().vision.headers[1]!.error).toBe("duplicateHeader");
    expect(form.getState().canSave).toBe(false);
  });

  it("is clean once an added header is removed again", () => {
    const form = loadedForm();
    form.addVisionHeader();
    expect(form.getState().dirty).toBe(true);
    form.removeVisionHeader(form.getState().vision.headers[1]!.id);
    expect(form.getState().dirty).toBe(false);
  });

  it("reseeds the headers from the saved configuration", () => {
    const form = loadedForm();
    form.addVisionHeader();
    const added = form.getState().vision.headers[1]!;
    form.setVisionHeaderName(added.id, "X-Title");
    form.setVisionHeaderValue(added.id, "byspace");
    form.startSave();
    form.applySaved(
      payload({ ...CONFIGURED, headers: { "X-Api-Key": { set: true }, "X-Title": { set: true } } }),
    );
    const headers = form.getState().vision.headers;
    expect(headers.map((row) => [row.name, row.stored, row.value])).toEqual([
      ["X-Api-Key", true, ""],
      ["X-Title", true, ""],
    ]);
    expect(form.getState().dirty).toBe(false);
  });
});
