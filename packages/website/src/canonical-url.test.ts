import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getDoc } from "./docs";
import { localizePath } from "./i18n";
import { buildLlmsTxt } from "./llms";
import server from "./server-entry";
import en from "./i18n/resources/en.json";
import zh from "./i18n/resources/zh-CN.json";

vi.mock("~/plugins/published", () => ({ handlePluginRegistryRequest: () => null }));
vi.mock("@tanstack/react-start/server", () => ({
  defaultStreamHandler: {},
  createStartHandler: () => () => new Response("local page"),
}));
vi.mock("~/latest-release", () => ({
  getLatestAndroidVersion: () => {
    throw Error("unused");
  },
}));

const fetchPage = (url: string) => server.fetch(new Request(url), {}, {} as ExecutionContext);

describe("BySpace local evaluation pages", () => {
  beforeEach(() => {
    vi.stubEnv("DEV", false);
  });
  afterEach(() => vi.unstubAllEnvs());
  it.each(["https://preview.example:8443", "http://127.0.0.1:3100", "https://build.example"])(
    "serves ordinary requests on %s",
    async (origin) => {
      const res = await fetchPage(origin + "/download?channel=nightly");
      expect(res.status).toBe(200);
      expect(res.headers.get("location")).toBeNull();
    },
  );
  it("redirects retired paths within the same origin, preserving locale and query", async () => {
    const response = await fetchPage("https://preview.example:8443/zh-CN/cloud?from=docs");
    expect(response.status).toBe(301);
    expect(response.headers.get("location")).toBe(
      "https://preview.example:8443/zh-CN/hub?from=docs",
    );
  });
  it.each(["en", "zh-CN"] as const)(
    "links the %s guide without advertising a release",
    async (locale) => {
      const data = locale === "en" ? en : zh;
      const doc = getDoc("installation", locale);
      expect(doc?.content).toContain("BySpace-windows-x64-local");
      const base = "https://preview.example:8443" + (locale === "en" ? "" : "/zh-CN");
      const guide = await fetchPage(base + "/docs/installation.md");
      expect(guide.status).toBe(200);
      expect(await guide.text()).toContain("BySpace-windows-x64-local");
      const index = buildLlmsTxt(locale);
      expect(await (await fetchPage(base + "/llms.txt")).text()).toEqual(index);
      expect(index).toMatch(/^# BySpace/);
      expect(index).toContain("(" + localizePath("/docs/installation", locale) + ")");
      expect(index).not.toContain("https://paseo.sh/");
      expect(data.home.metaTitle).toContain("BySpace");
      expect(data.landing.machines.laptopDescription).toContain("WebView2");
      expect(data.landing.closingCta.description).toContain("Windows x64");
    },
  );
});
