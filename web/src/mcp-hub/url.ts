// URL checks the MCP Hub form shares across sections. They mirror the daemon's validation, so a
// save the daemon would refuse is caught while typing.

const ENV_REFERENCE = /^\$[A-Za-z_][A-Za-z0-9_]*$/;

// Checks a trimmed, non-empty base URL or proxy: an absolute http(s) URL without query or
// fragment, or a $NAME environment reference. Credentials are allowed only where asked.
export function mcpHubUrlError(value: string, allowCredentials: boolean): "invalidUrl" | null {
  if (ENV_REFERENCE.test(value)) {
    return null;
  }
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return "invalidUrl";
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    return "invalidUrl";
  }
  if (!url.hostname || url.search || url.hash || value.endsWith("?") || value.endsWith("#")) {
    return "invalidUrl";
  }
  if (!allowCredentials && (url.username || url.password)) {
    return "invalidUrl";
  }
  return null;
}
