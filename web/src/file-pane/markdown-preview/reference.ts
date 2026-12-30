import { isExplorerPathVisible } from "@/file-explorer/visibility";
import { resolveWorkspaceFilePaths, type WorkspaceFileLocation } from "@/workspace/file-open";
import type { LiveFileTarget } from "../live-file/model";

// Parse location syntax before decoding so %23 and %3A stay literal name bytes.
export function documentReference(
  document: LiveFileTarget,
  href: string,
): WorkspaceFileLocation | null {
  const line = /(?:#L|:)(\d+)(?:-L?(\d+))?$/.exec(href);
  const raw = line ? href.slice(0, line.index) : href;
  const file = resolveWorkspaceFilePaths({
    workspaceRoot: document.cwd,
    path: document.path,
  })?.relativePath;
  if (!file) return null;
  const path = href.startsWith("#L") && !raw ? file : resolveSibling(document.cwd, file, raw);
  if (!path || !isExplorerPathVisible(path, true)) return null;
  if (!line) return { path };
  const lineStart = Number(line[1]);
  const lineEnd = line[2] ? Number(line[2]) : undefined;
  if (
    !Number.isSafeInteger(lineStart) ||
    lineStart < 1 ||
    (lineEnd !== undefined && (!Number.isSafeInteger(lineEnd) || lineEnd < lineStart))
  )
    return null;
  return { path, lineStart, ...(lineEnd ? { lineEnd } : {}) };
}

function resolveSibling(cwd: string, file: string, raw: string): string | null {
  if (!raw || /[?#\\]|%2f/i.test(raw)) return null;
  let relative: string;
  try {
    relative = decodeURIComponent(raw);
  } catch {
    return null;
  }
  if (
    /^(?:\/|~(?:\/|$)|[a-z][a-z0-9+.-]*:)/i.test(raw) ||
    /^(?:\/|~(?:\/|$)|[a-z]:)/i.test(relative) ||
    relative.includes("\\") ||
    relative.includes("\0")
  )
    return null;
  const directory = file.slice(0, file.lastIndexOf("/") + 1);
  if (relative.split("/").includes("") || /(^|\/)\.{1,2}$/.test(relative)) return null;
  return (
    resolveWorkspaceFilePaths({
      workspaceRoot: cwd,
      path: directory + relative,
    })?.relativePath ?? null
  );
}
