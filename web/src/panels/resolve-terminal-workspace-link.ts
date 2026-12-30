import { parseFileProtocolUrl } from "@/assistant-file-links/parse";
import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import { parentExplorerPath } from "@/file-explorer/explorer-paths";
import { isWorkspaceRootPath, resolveWorkspaceFilePaths } from "@/workspace/file-open";
import type {
  TerminalLocalFileLinkSource,
  TerminalLocalFileLinkTarget,
} from "@/terminal/local-links/terminal-local-link-provider";

type TerminalLinkDirectoryAccess = Pick<
  WorkspaceGitClient,
  "listDirectory" | "getDirectorySuggestions"
>;

async function findUniqueFileSuffix(
  connection: TerminalLinkDirectoryAccess,
  cwd: string,
  query: string,
): Promise<string | null> {
  const matches = await connection.getDirectorySuggestions({
    cwd,
    query,
    includeFiles: true,
    includeDirectories: false,
    matchMode: "suffix",
    limit: 2,
  });
  const match = matches.entries[0];
  if (matches.error || matches.entries.length !== 1 || match?.kind !== "file") return null;
  return resolveWorkspaceFilePaths({ path: match.path, workspaceRoot: cwd })?.relativePath ?? null;
}

function resolveLinkLocation(
  source: TerminalLocalFileLinkSource,
  cwd: string,
): Omit<TerminalLocalFileLinkTarget, "kind"> | null {
  const fileUrl = /^file:\/\/\//i.test(source.path) ? parseFileProtocolUrl(source.path) : null;
  const path = fileUrl?.path ?? source.path;
  if (path.includes("://") || (cwd.startsWith("/") && path.includes("\\"))) return null;
  return {
    path,
    lineStart: source.lineStart ?? fileUrl?.lineStart,
    lineEnd: source.lineEnd ?? fileUrl?.lineEnd,
  };
}

async function lookupExactLink({
  connection,
  cwd,
  relativePath,
  lineStart,
  lineEnd,
  isCurrent,
}: {
  connection: TerminalLinkDirectoryAccess;
  cwd: string;
  relativePath: string;
  lineStart?: number;
  lineEnd?: number;
  isCurrent: () => boolean;
}): Promise<TerminalLocalFileLinkTarget | null> {
  if (!isCurrent()) return null;
  const { entries } = await connection.listDirectory(cwd, parentExplorerPath(relativePath));
  if (!isCurrent()) return null;
  const entry = entries.find((candidate) => candidate.path === relativePath);
  if (!entry) return null;
  if (entry.kind === "directory") {
    return lineStart === undefined ? { path: relativePath, kind: "directory" } : null;
  }
  const paths = resolveWorkspaceFilePaths({ path: relativePath, workspaceRoot: cwd });
  return paths ? { path: paths.absolutePath, kind: "file", lineStart, lineEnd } : null;
}

export async function resolveTerminalWorkspaceLink({
  source,
  cwd,
  connection,
  isCurrent = () => true,
}: {
  source: TerminalLocalFileLinkSource;
  cwd: string;
  connection: TerminalLinkDirectoryAccess;
  isCurrent?: () => boolean;
}): Promise<TerminalLocalFileLinkTarget | null> {
  if (!isCurrent()) return null;
  const location = resolveLinkLocation(source, cwd);
  if (!location) return null;
  const { path, lineStart, lineEnd } = location;
  if (isWorkspaceRootPath({ path, workspaceRoot: cwd })) {
    return lineStart === undefined ? { path: ".", kind: "directory" } : null;
  }

  const resolved = resolveWorkspaceFilePaths({ path, workspaceRoot: cwd });
  if (!resolved?.relativePath) return null;

  const lookup = (relativePath: string) =>
    lookupExactLink({ connection, cwd, relativePath, lineStart, lineEnd, isCurrent });
  try {
    const exact = await lookup(resolved.relativePath);
    if (!isCurrent()) return null;
    if (exact || /[\\/]/.test(path)) {
      return exact;
    }

    // Preserve suffix references to files only when the Host returns a unique match.
    const relativePath = await findUniqueFileSuffix(connection, cwd, resolved.relativePath);
    if (!isCurrent() || !relativePath || relativePath === resolved.relativePath) return null;
    const target = await lookup(relativePath);
    return isCurrent() && target?.kind === "file" ? target : null;
  } catch {
    return null;
  }
}
