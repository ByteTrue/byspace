import { describeWorkspaceFilePath } from "@/command-center/workspace-file-search-model";
import { isExplorerPathVisible } from "@/file-explorer/visibility";

export interface DirectorySuggestionEntry {
  path: string;
  kind: "file" | "directory";
}

export interface FileFilterMatch {
  path: string;
  kind: "file" | "directory";
  name: string;
  directory: string;
}

export interface FileFilterResponse {
  query: string;
  entries: readonly DirectorySuggestionEntry[];
}

export type FileFilterView =
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "empty" }
  | { status: "results"; matches: FileFilterMatch[] };

export function resolveFileFilterView(input: {
  query: string;
  response: FileFilterResponse | undefined;
  error: string | null;
  isFetching: boolean;
  showHiddenFiles: boolean;
}): FileFilterView {
  if (input.error && !input.isFetching) {
    return { status: "error", message: input.error };
  }

  const matches =
    input.response?.query === input.query
      ? toFilterMatches(input.response.entries, input.showHiddenFiles)
      : [];

  if (matches.length > 0) {
    return { status: "results", matches };
  }

  if (input.response?.query === input.query && !input.isFetching) {
    return { status: "empty" };
  }

  return { status: "loading" };
}

function toFilterMatches(
  entries: readonly DirectorySuggestionEntry[],
  showHiddenFiles: boolean,
): FileFilterMatch[] {
  const matches: FileFilterMatch[] = [];
  for (const entry of entries) {
    if (!isExplorerPathVisible(entry.path, showHiddenFiles)) {
      continue;
    }
    const { name, directory } = describeWorkspaceFilePath(entry.path);
    matches.push({
      path: entry.path,
      kind: entry.kind,
      name,
      directory,
    });
  }
  return matches;
}
