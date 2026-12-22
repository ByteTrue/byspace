import type { HelloClientInfo } from "@/protocol/messages";

export interface WebNavigatorBrand {
  brand: string;
  version?: string;
}

export interface WebNavigatorUserAgentData {
  platform?: string;
  brands?: readonly WebNavigatorBrand[];
}

export interface WebIdentityInput {
  userAgent?: string;
  userAgentData?: WebNavigatorUserAgentData;
}

export interface AppClientIdentity {
  clientType: "browser";
  clientInfo: HelloClientInfo;
}

function parseBrowserNameFromBrands(
  brands: readonly WebNavigatorBrand[] | undefined,
): string | undefined {
  if (!brands || brands.length === 0) return undefined;
  const names = brands.map((entry) => entry.brand);
  if (names.some((brand) => /Microsoft Edge/i.test(brand))) return "Edge";
  if (names.some((brand) => /Opera/i.test(brand))) return "Opera";
  if (names.some((brand) => /Brave/i.test(brand))) return "Brave";
  if (names.some((brand) => /Google Chrome/i.test(brand))) return "Chrome";
  if (names.some((brand) => /Chromium/i.test(brand))) return "Chrome";
  return undefined;
}

function parseBrowserNameFromUserAgent(userAgent: string | undefined): string | undefined {
  if (!userAgent) return undefined;
  if (/Edg(?:A|iOS)?\//.test(userAgent)) return "Edge";
  if (/OPR\//.test(userAgent)) return "Opera";
  if (/(?:Firefox|FxiOS)\//.test(userAgent)) return "Firefox";
  if (/(?:Chrome|CriOS)\//.test(userAgent) && !/Edg(?:A|iOS)?\//.test(userAgent)) return "Chrome";
  if (/Safari\//.test(userAgent) && !/(?:Chrome|CriOS)\//.test(userAgent)) return "Safari";
  return undefined;
}

function parseOsNameFromPlatformHint(platform: string | undefined): string | undefined {
  if (!platform) return undefined;
  const normalized = platform.trim().toLowerCase();
  if (normalized === "macos" || normalized === "mac os" || normalized === "macintel") {
    return "macOS";
  }
  if (normalized === "windows" || normalized === "win32") return "Windows";
  if (normalized === "linux") return "Linux";
  if (normalized === "android") return "Android";
  if (normalized === "ios") return "iOS";
  if (normalized === "chrome os" || normalized === "chromeos") return "ChromeOS";
  return undefined;
}

function parseOsNameFromUserAgent(userAgent: string | undefined): string | undefined {
  if (!userAgent) return undefined;
  if (/iPhone|iPad|iPod/.test(userAgent)) return "iOS";
  if (/Android/.test(userAgent)) return "Android";
  if (/CrOS/.test(userAgent)) return "ChromeOS";
  if (/Windows NT|Win64|WOW64/.test(userAgent)) return "Windows";
  if (/Macintosh|Mac OS X/.test(userAgent)) return "macOS";
  if (/Linux|X11/.test(userAgent)) return "Linux";
  return undefined;
}

export function resolveWebClientIdentity(input: WebIdentityInput): AppClientIdentity {
  const browserName =
    parseBrowserNameFromBrands(input.userAgentData?.brands) ??
    parseBrowserNameFromUserAgent(input.userAgent);
  const osName =
    parseOsNameFromPlatformHint(input.userAgentData?.platform) ??
    parseOsNameFromUserAgent(input.userAgent);
  const name = browserName && osName ? `${browserName} on ${osName}` : browserName;

  return {
    clientType: "browser",
    clientInfo: {
      appKind: "web",
      platform: "web",
      ...(name ? { name: name.slice(0, 128) } : {}),
      ...(browserName ? { browserName: browserName.slice(0, 48) } : {}),
      ...(osName ? { osName: osName.slice(0, 48) } : {}),
    },
  };
}

function readNavigatorUserAgentData(
  navigatorValue: Navigator,
): WebNavigatorUserAgentData | undefined {
  if (!("userAgentData" in navigatorValue)) return undefined;
  const candidate: unknown = navigatorValue.userAgentData;
  if (typeof candidate !== "object" || candidate === null) return undefined;
  const platform =
    "platform" in candidate && typeof candidate.platform === "string"
      ? candidate.platform
      : undefined;
  const rawBrands =
    "brands" in candidate && Array.isArray(candidate.brands) ? candidate.brands : [];
  const brands: WebNavigatorBrand[] = [];
  for (const entry of rawBrands) {
    if (typeof entry !== "object" || entry === null) continue;
    if (!("brand" in entry) || typeof entry.brand !== "string") continue;
    const version =
      "version" in entry && typeof entry.version === "string" ? entry.version : undefined;
    brands.push({ brand: entry.brand, ...(version ? { version } : {}) });
  }
  return {
    ...(platform ? { platform } : {}),
    ...(brands.length > 0 ? { brands } : {}),
  };
}

export function detectBrowserClientInfo(): HelloClientInfo | undefined {
  if (typeof navigator === "undefined") return undefined;
  const identity = resolveWebClientIdentity({
    userAgent: navigator.userAgent ?? "",
    userAgentData: readNavigatorUserAgentData(navigator),
  });
  return identity.clientInfo;
}
