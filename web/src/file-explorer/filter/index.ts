import { useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { FileFilterField } from "./internal/field";
import type { FileFilterMatch } from "./internal/model";
import { FILE_FILTER_QUERY_KEY, FileFilterResults } from "./internal/results";
import { selectFileFilterQuery, useFileFilterStore } from "./internal/store";

export { FileFilterField, FileFilterResults, type FileFilterMatch };

export function useFileFilterQuery(stateKey: string): string {
  return useFileFilterStore((state) => selectFileFilterQuery(state, stateKey));
}

export function clearFileFilter(stateKey: string): void {
  useFileFilterStore.getState().clearQuery(stateKey);
}

export function useRefreshFileFilterResults(serverId: string): () => Promise<void> {
  const queryClient = useQueryClient();
  return useCallback(
    () =>
      queryClient.invalidateQueries({
        queryKey: [FILE_FILTER_QUERY_KEY, serverId],
      }),
    [queryClient, serverId],
  );
}
