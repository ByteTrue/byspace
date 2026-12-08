// Field checks shared by the MCP Hub settings form sections. They mirror what the daemon accepts,
// so the form can block a save the daemon would refuse.

export type McpHubFieldError = "invalidUrl" | "required";

const ENV_REFERENCE = /^\$[A-Za-z_][A-Za-z0-9_]*$/;

// An http(s) URL with a host and no query or fragment, or a $ENV reference.
export function urlError(value: string, allowCredentials: boolean): McpHubFieldError | null {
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

// The daemon's host decides which paths are absolute, and the client can't know it, so this
// accepts both a POSIX path and a Windows drive or UNC path.
export function isAbsolutePath(value: string): boolean {
  return value.startsWith("/") || /^[A-Za-z]:[\\/]/.test(value) || value.startsWith("\\\\");
}
