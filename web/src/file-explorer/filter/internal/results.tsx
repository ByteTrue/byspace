import { useMemo, type ReactElement, type ReactNode } from "react";
import { skipToken } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useFetchQuery } from "@/data/query";
import { useDebouncedValue } from "@/lib/use-debounced-value";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import { Spinner } from "@/ui/spinner";
import { resolveFileFilterView, type FileFilterMatch, type FileFilterResponse } from "./model";

export const FILE_FILTER_QUERY_KEY = "fileExplorerFilter";

const FILTER_DEBOUNCE_MS = 100;
const FILTER_STALE_MS = 10_000;
const FILTER_LIMIT = 80;

export function FileFilterResults({
  serverId,
  cwd,
  query,
  showHiddenFiles,
  renderMatch,
}: {
  serverId: string;
  cwd: string;
  query: string;
  showHiddenFiles: boolean;
  renderMatch: (match: FileFilterMatch) => ReactNode;
}): ReactElement {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit ?? null;
  const root = cwd.trim();
  const normalizedQuery = query.trim();
  const debouncedQuery = useDebouncedValue(normalizedQuery, FILTER_DEBOUNCE_MS);
  const activeQuery = normalizedQuery.length <= 1 ? normalizedQuery : debouncedQuery;
  const canQuery = Boolean(connection && root.length > 0 && activeQuery.length > 0);

  const searchQuery = useFetchQuery<FileFilterResponse>({
    dataShape: "list",
    staleTimeMs: FILTER_STALE_MS,
    queryKey: [FILE_FILTER_QUERY_KEY, serverId, root, activeQuery],
    enabled: canQuery,
    queryFn: canQuery
      ? async () => {
          const response = await connection!.getDirectorySuggestions({
            query: activeQuery,
            cwd: root,
            includeFiles: true,
            includeDirectories: true,
            limit: FILTER_LIMIT,
          });
          if (response.error) {
            throw new Error(response.error);
          }
          return {
            query: activeQuery,
            entries: response.entries,
          };
        }
      : skipToken,
  });

  const view = useMemo(() => {
    let error: string | null = null;
    if (searchQuery.error instanceof Error) {
      error = searchQuery.error.message;
    } else if (searchQuery.error) {
      error = t("common.errors.unexpected");
    }
    return resolveFileFilterView({
      query: normalizedQuery,
      response: searchQuery.data,
      error,
      isFetching: searchQuery.isFetching || activeQuery !== normalizedQuery,
      showHiddenFiles,
    });
  }, [
    activeQuery,
    normalizedQuery,
    searchQuery.data,
    searchQuery.error,
    searchQuery.isFetching,
    showHiddenFiles,
    t,
  ]);

  if (view.status === "loading") {
    return (
      <div className="flex items-center gap-2 px-3 py-3 text-xs text-muted-foreground">
        <Spinner className="size-3.5" />
        <span>{t("workspace.fileExplorer.filter.loading")}</span>
      </div>
    );
  }

  if (view.status === "error") {
    return <p className="px-3 py-3 text-xs text-destructive">{view.message}</p>;
  }

  if (view.status === "empty") {
    return (
      <p className="px-3 py-3 text-xs text-muted-foreground">
        {t("workspace.fileExplorer.filter.empty")}
      </p>
    );
  }

  return (
    <div data-testid="file-filter-results" className="min-h-0 flex-1 overflow-y-auto px-1.5 py-2">
      {view.matches.map((match) => renderMatch(match))}
    </div>
  );
}
