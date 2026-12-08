import { describe, expect, it } from "vitest";
import type { McpHubConfigResult } from "@/protocol/mcp-hub/rpc-schemas";
import { mcpHubFormLoad, openMcpHubForm } from "./form-model";

function payload(overrides: Partial<McpHubConfigResult["config"]["web"]> = {}) {
  return {
    status: "ok",
    requestId: "req",
    config: {
      capabilities: { vision: false, image: false, webSearch: true },
      web: {
        vendors: ["tavily", "exa-free"],
        apiKeys: { tavily: { set: true }, brave: { set: true } },
        baseUrls: { tavily: "https://tavily.example.test", brave: "https://brave.example.test" },
        proxy: { set: false },
        ...overrides,
      },
      vision: { api: "", baseUrl: "", model: "", apiKey: { set: false }, headers: {} },
      image: {
        default: { vendor: "", model: "", resolution: "auto" },
        outputDir: "",
        vendors: {},
      },
      video: {
        api: "",
        baseUrl: "",
        apiKey: { set: false },
        model: "",
        outputDir: "",
        headers: {},
      },
    },
    connectEntry: '{ "mcpServers": {} }',
    setupPrompts: { en: "en prompt", "zh-CN": "zh prompt" },
  } satisfies McpHubConfigResult;
}

function loadedForm(data: McpHubConfigResult = payload()) {
  const form = openMcpHubForm();
  form.applyLoad({ status: "loaded", data });
  return form;
}

describe("mcpHubFormLoad", () => {
  it("is connecting until the host is connected, then loading until the fetch answers", () => {
    expect(mcpHubFormLoad({ connected: false, data: undefined, error: null })).toEqual({
      status: "connecting",
    });
    expect(
      mcpHubFormLoad({ connected: false, data: undefined, error: new Error("closed") }),
    ).toEqual({ status: "connecting" });
    expect(mcpHubFormLoad({ connected: true, data: undefined, error: null })).toEqual({
      status: "loading",
    });
    expect(
      mcpHubFormLoad({ connected: true, data: undefined, error: new Error("timeout") }),
    ).toEqual({ status: "failed", failure: "unreachable" });
    const data = payload();
    expect(mcpHubFormLoad({ connected: false, data, error: null })).toEqual({
      status: "loaded",
      data,
    });
  });
});

describe("openMcpHubForm vendor keys", () => {
  it("says per vendor whether its key is required, optional or not taken", () => {
    const form = openMcpHubForm();
    form.applyLoad({
      status: "loaded",
      data: payload({ vendors: ["tavily", "you", "exa-free", "bing", "searxng"] }),
    });
    expect(form.getState().chain.map((row) => [row.vendor, row.key])).toEqual([
      ["tavily", "required"],
      ["you", "optional"],
      ["exa-free", "none"],
      ["bing", "none"],
      ["searxng", "none"],
    ]);
  });
});

describe("openMcpHubForm load gating", () => {
  it("renders nothing editable until the configuration arrives", () => {
    const form = openMcpHubForm();
    expect(form.getState().load).toEqual({ status: "connecting" });
    expect(form.getState().canSave).toBe(false);

    form.applyLoad({ status: "loading" });
    expect(form.getState().load).toEqual({ status: "loading" });

    form.applyLoad({ status: "loaded", data: payload() });
    const state = form.getState();
    expect(state.load).toEqual({ status: "loaded" });
    expect(state.capabilities.webSearch).toBe(true);
    expect(state.chain.map((row) => row.vendor)).toEqual(["tavily", "exa-free"]);
    expect(state.connectEntry).toBe('{ "mcpServers": {} }');
    expect(state.setupPrompts?.["zh-CN"]).toBe("zh prompt");
    expect(state.dirty).toBe(false);
  });

  it("shows a daemon error, such as a malformed file, instead of an empty form", () => {
    const form = openMcpHubForm();
    form.applyLoad(
      mcpHubFormLoad({
        connected: true,
        data: { status: "error", requestId: "req", error: "config_unreadable" },
        error: null,
      }),
    );
    expect(form.getState().load).toEqual({ status: "failed", failure: "config_unreadable" });
    expect(form.getState().canSave).toBe(false);
  });

  it("keeps in-progress edits when the configuration arrives again", () => {
    const form = loadedForm();
    form.setCapability("webSearch", false);
    form.applyLoad({ status: "loading" });
    form.applyLoad({ status: "loaded", data: payload({ vendors: ["bing"] }) });

    const state = form.getState();
    expect(state.load).toEqual({ status: "loaded" });
    expect(state.capabilities.webSearch).toBe(false);
    expect(state.chain.map((row) => row.vendor)).toEqual(["tavily", "exa-free"]);
  });

  it("follows a fresh configuration while nothing is edited", () => {
    const form = loadedForm();
    form.applyLoad({ status: "loaded", data: payload({ vendors: ["bing"] }) });
    expect(form.getState().chain.map((row) => row.vendor)).toEqual(["bing"]);
  });

  it("keeps the loaded form when a later fetch fails", () => {
    const form = loadedForm();
    form.applyLoad({ status: "failed", failure: "unreachable" });
    expect(form.getState().load).toEqual({ status: "loaded" });
  });
});

describe("openMcpHubForm secrets", () => {
  it("starts every secret at keep, reporting only whether it is set", () => {
    const state = loadedForm().getState();
    expect(state.chain[0]!.apiKey).toEqual({ stored: true, action: "keep", value: "" });
    expect(state.chain[1]!.apiKey).toEqual({ stored: false, action: "keep", value: "" });
    expect(state.proxy).toEqual({ stored: false, action: "keep", value: "" });
  });

  it("replaces a key when one is typed and keeps it again when the field is emptied", () => {
    const form = loadedForm();
    form.setVendorKey("tavily", "tvly-new");
    expect(form.getState().chain[0]!.apiKey).toEqual({
      stored: true,
      action: "replace",
      value: "tvly-new",
    });
    expect(form.getState().dirty).toBe(true);

    form.setVendorKey("tavily", "");
    expect(form.getState().chain[0]!.apiKey.action).toBe("keep");
    expect(form.getState().dirty).toBe(false);
  });

  it("clears a stored key and can undo the clear", () => {
    const form = loadedForm();
    form.clearVendorKey("tavily");
    expect(form.getState().chain[0]!.apiKey).toEqual({ stored: true, action: "clear", value: "" });
    expect(form.getState().dirty).toBe(true);

    form.keepVendorKey("tavily");
    expect(form.getState().chain[0]!.apiKey.action).toBe("keep");
    expect(form.getState().dirty).toBe(false);
  });

  it("sends an intent only for the secrets that changed", () => {
    const form = loadedForm(payload({ proxy: { set: true } }));
    form.setVendorKey("exa-free", "unused");
    form.setVendorKey("exa-free", "");
    form.setVendorKey("tavily", "tvly-new");
    form.clearProxy();

    expect(form.startSave()).toEqual({
      capabilities: { vision: false, image: false, webSearch: true },
      web: {
        vendors: ["tavily", "exa-free"],
        apiKeys: { tavily: { action: "replace", value: "tvly-new" } },
        baseUrls: { tavily: "https://tavily.example.test", brave: "https://brave.example.test" },
        proxy: { action: "clear" },
      },
    });
  });

  it("validates a typed proxy, which may carry credentials", () => {
    const form = loadedForm();
    form.setProxy("socks5://proxy.example.test");
    expect(form.getState().proxyError).toBe("invalidUrl");
    expect(form.getState().canSave).toBe(false);

    form.setProxy("http://user@proxy.example.test:8080");
    expect(form.getState().proxyError).toBeNull();
    expect(form.getState().canSave).toBe(true);
  });
});

describe("openMcpHubForm dirty tracking", () => {
  it("is clean when every edit is undone", () => {
    const form = loadedForm();
    expect(form.getState().canSave).toBe(false);

    form.setCapability("webSearch", false);
    expect(form.getState().dirty).toBe(true);
    expect(form.getState().canSave).toBe(true);
    form.setCapability("webSearch", true);
    expect(form.getState().dirty).toBe(false);

    form.setVendorBaseUrl("tavily", "https://other.example.test");
    expect(form.getState().dirty).toBe(true);
    form.setVendorBaseUrl("tavily", "https://tavily.example.test");
    expect(form.getState().dirty).toBe(false);
  });

  it("treats a blank base URL as unset", () => {
    const form = loadedForm();
    form.setVendorBaseUrl("exa-free", "   ");
    expect(form.getState().dirty).toBe(false);
  });

  it("discards every edit", () => {
    const form = loadedForm();
    form.setCapability("webSearch", false);
    form.setVendorKey("tavily", "tvly-new");
    form.removeVendor("exa-free");
    form.discard();

    const state = form.getState();
    expect(state.dirty).toBe(false);
    expect(state.capabilities.webSearch).toBe(true);
    expect(state.chain.map((row) => row.vendor)).toEqual(["tavily", "exa-free"]);
    expect(state.chain[0]!.apiKey.action).toBe("keep");
  });

  it("validates base URLs, and requires one for SearXNG", () => {
    const form = loadedForm();
    form.setVendorBaseUrl("tavily", "ftp://tavily.example.test");
    expect(form.getState().chain[0]!.baseUrlError).toBe("invalidUrl");
    expect(form.getState().canSave).toBe(false);

    form.setVendorBaseUrl("tavily", "$TAVILY_BASE_URL");
    expect(form.getState().chain[0]!.baseUrlError).toBeNull();

    form.addVendor("searxng");
    const searxng = form.getState().chain.find((row) => row.vendor === "searxng");
    expect(searxng?.baseUrlError).toBe("required");
    expect(form.getState().canSave).toBe(false);

    form.setVendorBaseUrl("searxng", "https://search.example.test");
    expect(form.getState().canSave).toBe(true);
  });
});

describe("openMcpHubForm vendor chain", () => {
  it("adds a vendor at the end and offers only vendors outside the chain", () => {
    const form = loadedForm();
    expect(form.getState().availableVendors).not.toContain("tavily");
    expect(form.getState().availableVendors).toContain("brave");

    form.addVendor("brave");
    const state = form.getState();
    expect(state.chain.map((row) => row.vendor)).toEqual(["tavily", "exa-free", "brave"]);
    expect(state.chain[2]!.apiKey.stored).toBe(true);
    expect(state.chain[2]!.baseUrl).toBe("https://brave.example.test");
    expect(state.availableVendors).not.toContain("brave");
  });

  it("reorders the chain and is clean again in the original order", () => {
    const form = loadedForm();
    form.reorderVendors(["exa-free", "tavily"]);
    expect(form.getState().chain.map((row) => row.vendor)).toEqual(["exa-free", "tavily"]);
    expect(form.getState().dirty).toBe(true);
    expect(form.startSave()?.web?.vendors).toEqual(["exa-free", "tavily"]);

    const fresh = loadedForm();
    fresh.reorderVendors(["exa-free", "tavily"]);
    fresh.reorderVendors(["tavily", "exa-free"]);
    expect(fresh.getState().dirty).toBe(false);
  });

  it("ignores an order that is not the chain's own vendors", () => {
    const form = loadedForm();
    form.reorderVendors(["tavily"]);
    form.reorderVendors(["tavily", "brave"]);
    form.reorderVendors(["tavily", "tavily"]);
    expect(form.getState().chain.map((row) => row.vendor)).toEqual(["tavily", "exa-free"]);
    expect(form.getState().dirty).toBe(false);
  });

  it("keeps a removed vendor's key and base URL on the daemon", () => {
    const form = loadedForm();
    form.removeVendor("tavily");
    expect(form.startSave()?.web).toEqual({
      vendors: ["exa-free"],
      apiKeys: {},
      baseUrls: { tavily: "https://tavily.example.test", brave: "https://brave.example.test" },
      proxy: { action: "keep" },
    });
  });
});

describe("openMcpHubForm saving", () => {
  it("marks the form saving and rejects a second save", () => {
    const form = loadedForm();
    form.setCapability("webSearch", false);
    expect(form.startSave()).not.toBeNull();
    expect(form.getState().saving).toBe(true);
    expect(form.getState().canSave).toBe(false);
    expect(form.startSave()).toBeNull();
  });

  it("reseeds from the saved configuration, resetting secret intents", () => {
    const form = loadedForm();
    form.setVendorKey("exa-free", "exa-key");
    form.startSave();
    form.applySaved(
      payload({
        apiKeys: { tavily: { set: true }, "exa-free": { set: true }, brave: { set: true } },
      }),
    );

    const state = form.getState();
    expect(state.saving).toBe(false);
    expect(state.dirty).toBe(false);
    expect(state.chain[1]!.apiKey).toEqual({ stored: true, action: "keep", value: "" });
  });

  it("keeps the edits and shows the daemon's error code when the save is rejected", () => {
    const form = loadedForm();
    form.setVendorKey("tavily", "tvly-new");
    form.startSave();
    form.applySaved({ status: "error", requestId: "req", error: "settings_rejected" });

    const state = form.getState();
    expect(state.saving).toBe(false);
    expect(state.saveError).toBe("settings_rejected");
    expect(state.chain[0]!.apiKey.value).toBe("tvly-new");
    expect(state.canSave).toBe(true);
  });

  it("keeps the edits when the save gets no answer", () => {
    const form = loadedForm();
    form.setVendorKey("tavily", "tvly-new");
    form.startSave();
    form.applySaveFailed("unreachable");

    const state = form.getState();
    expect(state.saving).toBe(false);
    expect(state.saveError).toBe("unreachable");
    expect(state.chain[0]!.apiKey.value).toBe("tvly-new");
    expect(state.canSave).toBe(true);

    form.setVendorKey("tavily", "tvly-newer");
    expect(form.getState().saveError).toBeNull();
  });

  it("asks to copy the entry again after a save changes the capabilities", () => {
    const form = loadedForm();
    form.setVendorKey("tavily", "tvly-new");
    form.startSave();
    form.applySaved(payload());
    expect(form.getState().recopyNeeded).toBe(false);

    form.setCapability("vision", true);
    form.startSave();
    const saved = payload();
    form.applySaved({
      ...saved,
      config: { ...saved.config, capabilities: { vision: true, image: false, webSearch: true } },
    });
    expect(form.getState().recopyNeeded).toBe(true);

    form.markEntryCopied();
    expect(form.getState().recopyNeeded).toBe(false);
  });

  it("stops publishing after close", () => {
    const form = loadedForm();
    let calls = 0;
    form.subscribe(() => {
      calls += 1;
    });
    form.close();
    form.setCapability("webSearch", false);
    expect(calls).toBe(0);
  });
});
