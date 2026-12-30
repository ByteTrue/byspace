import { isAbsolutePath } from "../lib/path";

interface BuildAbsoluteExplorerPathInput {
  workspaceRoot: string;
  entryPath: string;
}

export function buildAbsoluteExplorerPath({
  workspaceRoot,
  entryPath,
}: BuildAbsoluteExplorerPathInput): string {
  if (!workspaceRoot || isAbsolutePath(entryPath)) return entryPath;
  const separator = workspaceRoot.includes("\\") ? "\\" : "/";
  const base = workspaceRoot.replace(/[\\/]+$/, "");
  if (!entryPath || entryPath === ".") {
    return !base || /^[a-z]:$/i.test(base) ? base + separator : base;
  }
  return base + separator + entryPath.replace(/[\\/]+/g, separator);
}

export function parentExplorerPath(entryPath: string): string {
  const separatorIndex = entryPath.lastIndexOf("/");
  return separatorIndex > 0 ? entryPath.slice(0, separatorIndex) : ".";
}
