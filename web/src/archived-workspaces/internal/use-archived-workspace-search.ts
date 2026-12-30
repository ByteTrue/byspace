import { useEffect, useState } from "react";
import { useWorkspaceHistory } from "./use-workspace-history";
const SEARCH_DEBOUNCE_MS = 180;

export function useDebouncedSearch(value: string): string {
  const trimmed = value.trim();
  const [debounced, setDebounced] = useState(trimmed);

  useEffect(() => {
    if (!trimmed) {
      setDebounced("");
      return;
    }
    const timer = setTimeout(() => setDebounced(trimmed), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [trimmed]);

  return trimmed ? debounced : "";
}

export function useArchivedWorkspaceSearch(query: string, enabled: boolean) {
  const search = useDebouncedSearch(query);
  const searching = search !== query.trim();
  const history = useWorkspaceHistory(null, search, enabled && !searching);
  return { ...history, search, searching };
}
