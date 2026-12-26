import { scorePathMatch } from "@/protocol/search/text-match";

export interface WorkspaceFileSearchEntry {
  path: string;
  name: string;
  directory: string;
}

export interface WorkspaceFileSearchResult {
  serverId: string;
  cwd: string;
  epoch: number;
  entries: readonly WorkspaceFileSearchEntry[];
}

export function workspaceFileSearchQueryKey(serverId: string, cwd: string | null, query: string) {
  return ["command-center-files", serverId, cwd, query] as const;
}

export function selectWorkspaceFileSearchEntries(input: {
  active: boolean;
  failed: boolean;
  loading: boolean;
  serverId: string;
  cwd: string | null;
  epoch: number;
  query: string;
  data: WorkspaceFileSearchResult | null | undefined;
}): readonly WorkspaceFileSearchEntry[] {
  const { active, failed, loading, serverId, cwd, epoch, query, data } = input;
  if (!active || failed || !cwd || !data) return [];
  if (data.serverId !== serverId || data.cwd !== cwd || data.epoch !== epoch) return [];
  if (!loading) return data.entries;
  return data.entries.filter((entry) => scorePathMatch(query.trim(), entry.path));
}

export function describeWorkspaceFilePath(path: string): WorkspaceFileSearchEntry {
  const normalized = path.replace(/\\/g, "/");
  const separator = normalized.lastIndexOf("/");
  return {
    path: normalized,
    name: separator >= 0 ? normalized.slice(separator + 1) : normalized,
    directory: separator >= 0 ? normalized.slice(0, separator) : "",
  };
}
