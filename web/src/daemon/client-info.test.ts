import { describe, expect, it } from "vitest";
import { resolveWebClientIdentity } from "./client-info";

describe("resolveWebClientIdentity", () => {
  it("identifies browsers and operating systems from userAgent and userAgentData", () => {
    expect(
      resolveWebClientIdentity({
        userAgent:
          "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
      }),
    ).toEqual({
      clientType: "browser",
      clientInfo: {
        appKind: "web",
        platform: "web",
        browserName: "Chrome",
        osName: "macOS",
        name: "Chrome on macOS",
      },
    });

    expect(
      resolveWebClientIdentity({
        userAgent:
          "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0",
      }),
    ).toEqual({
      clientType: "browser",
      clientInfo: {
        appKind: "web",
        platform: "web",
        browserName: "Firefox",
        osName: "Windows",
        name: "Firefox on Windows",
      },
    });

    expect(
      resolveWebClientIdentity({
        userAgent:
          "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Safari/605.1.15",
      }),
    ).toEqual({
      clientType: "browser",
      clientInfo: {
        appKind: "web",
        platform: "web",
        browserName: "Safari",
        osName: "macOS",
        name: "Safari on macOS",
      },
    });

    expect(
      resolveWebClientIdentity({
        userAgent:
          "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
        userAgentData: {
          platform: "Linux",
          brands: [{ brand: "Microsoft Edge", version: "131" }],
        },
      }),
    ).toEqual({
      clientType: "browser",
      clientInfo: {
        appKind: "web",
        platform: "web",
        browserName: "Edge",
        osName: "Linux",
        name: "Edge on Linux",
      },
    });
  });

  it("falls back to the browser name when the operating system is unknown", () => {
    expect(
      resolveWebClientIdentity({
        userAgent: "Mozilla/5.0 (Unknown) AppleWebKit/537.36 Safari/537.36",
      }),
    ).toEqual({
      clientType: "browser",
      clientInfo: {
        appKind: "web",
        platform: "web",
        browserName: "Safari",
        name: "Safari",
      },
    });
  });
});
