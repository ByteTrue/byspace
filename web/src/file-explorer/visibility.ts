import type { ExplorerEntry } from "@/stores/session-store";

export function isHiddenExplorerPath(path: string): boolean {
  return path
    .split("/")
    .some((segment) => segment !== "." && segment !== ".." && segment.startsWith("."));
}

export function isExplorerPathVisible(path: string, showHiddenFiles: boolean): boolean {
  // Wire entries use slash-separated relative names. Never turn a literal
  // backslash or home alias into a different tab target.
  if (
    path.includes("\\") ||
    path.includes("\0") ||
    /^[A-Za-z]:/.test(path) ||
    path === "~" ||
    path.startsWith("~/") ||
    path.split("/").some((part) => !part || part === "." || part === "..")
  )
    return false;
  return showHiddenFiles || !isHiddenExplorerPath(path);
}

export function filterVisibleExplorerEntries(
  entries: ExplorerEntry[],
  showHiddenFiles: boolean,
): ExplorerEntry[] {
  return entries.filter((entry) => isExplorerPathVisible(entry.path, showHiddenFiles));
}
