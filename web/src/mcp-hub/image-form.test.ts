import { describe, expect, it } from "vitest";
import type {
  McpHubConfigResult,
  McpHubImageSettings,
  McpHubVideoSettings,
} from "@/protocol/mcp-hub/rpc-schemas";
import { openMcpHubForm } from "./form-model";

const NO_VIDEO: McpHubVideoSettings = {
  api: "",
  baseUrl: "",
  apiKey: { set: false },
  model: "",
  outputDir: "",
  headers: {},
};

function payload(
  image: Partial<McpHubImageSettings> = {},
  video: Partial<McpHubVideoSettings> = {},
): McpHubConfigResult {
  return {
    status: "ok",
    requestId: "req",
    config: {
      capabilities: { vision: false, image: true, webSearch: false },
      web: { vendors: [], apiKeys: {}, baseUrls: {}, proxy: { set: false } },
      vision: { api: "", baseUrl: "", model: "", apiKey: { set: false }, headers: {} },
      image: {
        default: { vendor: "openai", model: "gpt-image-1", resolution: "2K" },
        outputDir: "/Users/me/Pictures/hub",
        vendors: {
          gemini: { api: "gemini", baseUrl: "", apiKey: { set: false }, headers: {} },
          openai: {
            api: "openai",
            baseUrl: "https://images.example.test/v1",
            apiKey: { set: true },
            headers: { "X-Tenant": { set: true } },
          },
        },
        ...image,
      },
      video: { ...NO_VIDEO, ...video },
    },
    connectEntry: "{}",
    setupPrompts: { en: "en", "zh-CN": "zh" },
  };
}

function loadedForm(data: McpHubConfigResult = payload()) {
  const form = openMcpHubForm();
  form.applyLoad({ status: "loaded", data });
  return form;
}

describe("openMcpHubForm image section", () => {
  it("shows the stored image vendors without their secrets", () => {
    const image = loadedForm().getState().image;
    expect(image.vendors.map((row) => [row.vendor, row.api])).toEqual([
      ["gemini", "gemini"],
      ["openai", "openai"],
    ]);
    const openai = image.vendors[1]!;
    expect(openai.apiKey).toEqual({ stored: true, action: "keep", value: "" });
    expect(openai.baseUrl).toBe("https://images.example.test/v1");
    expect(openai.headers).toEqual([
      expect.objectContaining({ name: "X-Tenant", stored: true, value: "", error: null }),
    ]);
    expect(image.defaultVendor).toBe("openai");
    expect(image.model).toBe("gpt-image-1");
    expect(image.resolution).toBe("2K");
    expect(image.outputDir).toBe("/Users/me/Pictures/hub");
    expect(image.video.api).toBe("");
  });

  it("leaves the image and video sections out of a save that does not touch them", () => {
    const form = loadedForm();
    form.setCapability("webSearch", true);
    const update = form.startSave();
    expect(update).not.toBeNull();
    expect(update).not.toHaveProperty("image");
    expect(update).not.toHaveProperty("video");
  });

  it("numbers vendors that share a protocol so the page can tell them apart", () => {
    const form = loadedForm();
    form.editImage({ type: "addVendor", api: "openai" });
    expect(form.getState().image.vendors.map((row) => [row.vendor, row.api, row.ordinal])).toEqual([
      ["gemini", "gemini", null],
      ["openai", "openai", 1],
      ["openai-2", "openai", 2],
    ]);

    form.editImage({ type: "setVendorApi", vendor: "openai-2", api: "ark" });
    expect(form.getState().image.vendors.map((row) => row.ordinal)).toEqual([null, null, null]);
  });

  it("names an added vendor after its protocol and makes the first one the default", () => {
    const form = loadedForm(
      payload({ default: { vendor: "", model: "", resolution: "auto" }, vendors: {} }),
    );
    form.editImage({ type: "addVendor", api: "ark" });
    form.editImage({ type: "addVendor", api: "ark" });

    let image = form.getState().image;
    expect(image.vendors.map((row) => row.vendor)).toEqual(["ark", "ark-2"]);
    expect(image.defaultVendor).toBe("ark");
    // An untouched model field is incomplete but not yet wrong.
    expect(image.modelError).toBeNull();
    expect(form.getState().canSave).toBe(false);
    form.editImage({ type: "touchModel" });
    expect(form.getState().image.modelError).toBe("required");

    form.editImage({ type: "setModel", value: " seedream-4 " });
    form.editImage({ type: "setVendorKey", vendor: "ark", value: "ark-key" });
    image = form.getState().image;
    expect(image.modelError).toBeNull();

    expect(form.startSave()?.image).toEqual({
      default: { vendor: "ark", model: "seedream-4", resolution: "auto" },
      outputDir: "/Users/me/Pictures/hub",
      vendors: {
        ark: {
          api: "ark",
          baseUrl: "",
          apiKey: { action: "replace", value: "ark-key" },
          headers: {},
        },
        "ark-2": { api: "ark", baseUrl: "", apiKey: { action: "clear" }, headers: {} },
      },
    });
  });

  it("asks for a new default after the default vendor is removed", () => {
    const form = loadedForm();
    form.editImage({ type: "removeVendor", vendor: "openai" });

    let image = form.getState().image;
    expect(image.vendors.map((row) => row.vendor)).toEqual(["gemini"]);
    expect(image.defaultVendor).toBe("");
    expect(image.defaultVendorError).toBe("required");
    expect(form.getState().canSave).toBe(false);

    form.editImage({ type: "setDefaultVendor", vendor: "gemini" });
    form.editImage({ type: "setModel", value: "gemini-2.5-flash-image" });
    image = form.getState().image;
    expect(image.defaultVendorError).toBeNull();
    expect(form.getState().canSave).toBe(true);

    const saved = form.startSave()?.image;
    expect(Object.keys(saved?.vendors ?? {})).toEqual(["gemini"]);
    expect(saved?.default).toEqual({
      vendor: "gemini",
      model: "gemini-2.5-flash-image",
      resolution: "2K",
    });
  });

  it("only offers a configured vendor as the default", () => {
    const form = loadedForm();
    form.editImage({ type: "setDefaultVendor", vendor: "dashscope" });
    expect(form.getState().image.defaultVendor).toBe("openai");
  });

  it("does not resurrect a removed vendor's stored key when the name comes back", () => {
    const form = loadedForm();
    form.editImage({ type: "removeVendor", vendor: "openai" });
    form.editImage({ type: "addVendor", api: "openai" });

    const row = form.getState().image.vendors.find((entry) => entry.vendor === "openai");
    expect(row?.apiKey).toEqual({ stored: false, action: "keep", value: "" });
    expect(row?.headers).toEqual([]);
    form.editImage({ type: "setDefaultVendor", vendor: "openai" });
    expect(form.startSave()?.image?.vendors.openai).toEqual({
      api: "openai",
      baseUrl: "",
      apiKey: { action: "clear" },
      headers: {},
    });
  });

  it("keeps, replaces or clears a stored vendor key", () => {
    const form = loadedForm();
    form.editImage({ type: "setVendorKey", vendor: "openai", value: "sk-new" });
    expect(form.getState().image.vendors[1]!.apiKey.action).toBe("replace");
    form.editImage({ type: "keepVendorKey", vendor: "openai" });
    expect(form.getState().dirty).toBe(false);
    form.editImage({ type: "clearVendorKey", vendor: "openai" });
    expect(form.startSave()?.image?.vendors.openai?.apiKey).toEqual({ action: "clear" });
  });

  it("validates the vendor base URL", () => {
    const form = loadedForm();
    form.editImage({ type: "setVendorBaseUrl", vendor: "gemini", value: "ftp://nope" });
    expect(form.getState().image.vendors[0]!.baseUrlError).toBe("invalidUrl");
    expect(form.getState().canSave).toBe(false);
    form.editImage({ type: "setVendorBaseUrl", vendor: "gemini", value: "$GEMINI_BASE_URL" });
    expect(form.getState().image.vendors[0]!.baseUrlError).toBeNull();
    expect(form.getState().canSave).toBe(true);
  });

  it("requires absolute output directories", () => {
    const form = loadedForm();
    form.editImage({ type: "setOutputDir", value: "images/out" });
    expect(form.getState().image.outputDirError).toBe("notAbsolute");
    expect(form.getState().canSave).toBe(false);

    for (const dir of ["C:\\Users\\me\\out", "D:/out", "\\\\nas\\share", "/tmp/out", ""]) {
      form.editImage({ type: "setOutputDir", value: dir });
      expect(form.getState().image.outputDirError).toBeNull();
    }

    form.editImage({ type: "setVideoApi", api: "ark" });
    form.editImage({ type: "setVideoModel", value: "seedance" });
    form.editImage({ type: "setVideoOutputDir", value: "./videos" });
    expect(form.getState().image.video.outputDirError).toBe("notAbsolute");
    expect(form.getState().canSave).toBe(false);
  });

  it("sends custom headers by name, keeping stored values and removing dropped ones", () => {
    const form = loadedForm();
    const owner = { kind: "imageVendor", vendor: "openai" } as const;
    const tenant = form.getState().image.vendors[1]!.headers[0]!;

    form.editImage({ type: "addHeader", owner });
    let headers = form.getState().image.vendors[1]!.headers;
    const added = headers[1]!;
    expect(added).toMatchObject({ name: "", stored: false, error: "required" });
    expect(form.getState().canSave).toBe(false);

    form.editImage({ type: "setHeaderValue", owner, id: added.id, value: "org-1" });
    form.editImage({ type: "setHeaderName", owner, id: added.id, name: "x-tenant" });
    expect(form.getState().image.vendors[1]!.headers[1]!.error).toBe("duplicateHeader");
    form.editImage({ type: "setHeaderName", owner, id: added.id, name: "Bad Header" });
    expect(form.getState().image.vendors[1]!.headers[1]!.error).toBe("invalidHeaderName");
    form.editImage({ type: "setHeaderName", owner, id: added.id, name: "X-Org" });
    headers = form.getState().image.vendors[1]!.headers;
    expect(headers[1]).toMatchObject({ error: null });
    expect(form.getState().canSave).toBe(true);

    expect(form.startSave()?.image?.vendors.openai?.headers).toEqual({
      "X-Tenant": { action: "keep" },
      "X-Org": { action: "replace", value: "org-1" },
    });

    const second = loadedForm();
    second.editImage({ type: "setHeaderValue", owner, id: tenant.id, value: "tenant-2" });
    expect(second.startSave()?.image?.vendors.openai?.headers).toEqual({
      "X-Tenant": { action: "replace", value: "tenant-2" },
    });

    const third = loadedForm();
    third.editImage({ type: "removeHeader", owner, id: tenant.id });
    expect(third.startSave()?.image?.vendors.openai?.headers).toEqual({});
  });

  it("does not validate or send image edits while Image is off", () => {
    const form = loadedForm();
    form.editImage({ type: "setOutputDir", value: "relative" });
    form.setCapability("image", false);
    expect(form.getState().canSave).toBe(true);
    const update = form.startSave();
    expect(update?.capabilities?.image).toBe(false);
    expect(update).not.toHaveProperty("image");
  });

  it("discards image edits with the rest of the form", () => {
    const form = loadedForm();
    form.editImage({ type: "removeVendor", vendor: "gemini" });
    expect(form.getState().dirty).toBe(true);
    form.discard();
    expect(form.getState().dirty).toBe(false);
    expect(form.getState().image.vendors).toHaveLength(2);
  });
});

describe("openMcpHubForm video section", () => {
  it("needs a model once a video vendor is chosen and sends its key intent", () => {
    const form = loadedForm();
    form.editImage({ type: "setVideoApi", api: "openai-videos" });
    expect(form.getState().image.video.modelError).toBeNull();
    expect(form.getState().canSave).toBe(false);
    form.editImage({ type: "touchVideoModel" });
    expect(form.getState().image.video.modelError).toBe("required");

    form.editImage({ type: "setVideoModel", value: "sora-2" });
    form.editImage({ type: "setVideoKey", value: "sk-video" });
    form.editImage({ type: "setVideoOutputDir", value: "/Users/me/Movies" });
    const update = form.startSave();
    expect(update).not.toHaveProperty("image");
    expect(update?.video).toEqual({
      api: "openai-videos",
      baseUrl: "",
      apiKey: { action: "replace", value: "sk-video" },
      model: "sora-2",
      outputDir: "/Users/me/Movies",
      headers: {},
    });
  });

  it("keeps or clears a stored video key", () => {
    const stored = payload(
      {},
      {
        api: "ark",
        apiKey: { set: true },
        model: "seedance",
        headers: { "X-Region": { set: true } },
      },
    );
    const form = loadedForm(stored);
    const video = form.getState().image.video;
    expect(video.apiKey).toEqual({ stored: true, action: "keep", value: "" });
    expect(video.headers.map((row) => row.name)).toEqual(["X-Region"]);

    form.editImage({ type: "setVideoModel", value: "seedance-pro" });
    expect(form.startSave()?.video).toMatchObject({
      apiKey: { action: "keep" },
      headers: { "X-Region": { action: "keep" } },
    });

    const cleared = loadedForm(stored);
    cleared.editImage({ type: "clearVideoKey" });
    expect(cleared.startSave()?.video?.apiKey).toEqual({ action: "clear" });
  });

  it("removes the video vendor and its secrets when video is turned off", () => {
    const form = loadedForm(
      payload(
        {},
        { api: "ark", apiKey: { set: true }, model: "seedance", headers: { "X-A": { set: true } } },
      ),
    );
    form.editImage({ type: "setVideoApi", api: "" });
    expect(form.getState().canSave).toBe(true);
    expect(form.startSave()?.video).toEqual({
      api: "",
      baseUrl: "",
      apiKey: { action: "clear" },
      model: "",
      outputDir: "",
      headers: {},
    });
  });
});
