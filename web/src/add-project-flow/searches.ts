import { useFetchQuery } from "@/data/query";
import { useDebouncedValue } from "@/lib/use-debounced-value";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import type { GithubRepositoryChoice } from "./model";
import { resolveSearch, type SearchAnswer, type SearchResult } from "./search-result";

const EMPTY_PATHS: string[] = [];
const EMPTY_REPOSITORIES: GithubRepositoryChoice[] = [];
const DEBOUNCE_MS = 250;

function readSearchFailure(isError: boolean, error: unknown, fallback: string): string | null {
  if (!isError) return null;
  if (error instanceof Error && error.message) return error.message;
  return fallback;
}

export function useDirectorySearch(
  hostId: string | null,
  query: string,
  enabled: boolean,
): SearchResult<string> {
  const connection = useHostRuntimeConnection(hostId ?? "")?.workspaceGit ?? null;
  const debouncedQuery = useDebouncedValue(query, DEBOUNCE_MS);
  const canQuery = Boolean(enabled && hostId && connection);

  const directoryQuery = useFetchQuery<SearchAnswer<string>>({
    queryKey: ["add-project-flow-directories", hostId, debouncedQuery],
    queryFn: async () => {
      if (!connection || !hostId) {
        return { hostId, query: debouncedQuery, items: EMPTY_PATHS, error: null };
      }
      const payload = await connection.getDirectorySuggestions({
        query: debouncedQuery,
        includeDirectories: true,
        includeFiles: false,
        limit: 30,
      });
      return {
        hostId,
        query: debouncedQuery,
        items:
          payload.entries?.flatMap((entry) => (entry.kind === "directory" ? [entry.path] : [])) ??
          EMPTY_PATHS,
        error: payload.error ?? null,
      };
    },
    enabled: canQuery && Boolean(debouncedQuery.trim()),
    dataShape: "list",
    retry: false,
    staleTimeMs: 15_000,
  });

  const failed = readSearchFailure(
    directoryQuery.isError,
    directoryQuery.error,
    "Unable to search folders",
  );

  return resolveSearch({
    enabled: canQuery && Boolean(query.trim()),
    hostId,
    query,
    debouncedQuery,
    data: directoryQuery.data,
    failed,
    empty: EMPTY_PATHS,
  });
}

export function useGithubRepositorySearch(
  hostId: string | null,
  query: string,
  enabled: boolean,
): SearchResult<GithubRepositoryChoice> {
  const connection = useHostRuntimeConnection(hostId ?? "")?.workspaceGit ?? null;
  const debouncedQuery = useDebouncedValue(query, DEBOUNCE_MS);
  const canQuery = Boolean(enabled && hostId && connection);

  const githubQuery = useFetchQuery<SearchAnswer<GithubRepositoryChoice>>({
    queryKey: ["add-project-flow-github", hostId, debouncedQuery],
    queryFn: async () => {
      if (!connection || !hostId) {
        return { hostId, query: debouncedQuery, items: EMPTY_REPOSITORIES, error: null };
      }
      const payload = await connection.searchGithubRepositories({
        query: debouncedQuery,
        limit: 30,
      });
      return {
        hostId,
        query: debouncedQuery,
        items: payload.repositories ?? EMPTY_REPOSITORIES,
        error: payload.error ?? null,
      };
    },
    enabled: canQuery,
    dataShape: "list",
    retry: false,
    staleTimeMs: 15_000,
  });

  const failed = readSearchFailure(
    githubQuery.isError,
    githubQuery.error,
    "Unable to search GitHub",
  );

  return resolveSearch({
    enabled: canQuery,
    hostId,
    query,
    debouncedQuery,
    data: githubQuery.data,
    failed,
    empty: EMPTY_REPOSITORIES,
  });
}
