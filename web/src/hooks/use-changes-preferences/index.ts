import { useCallback } from "react";
import localStorageAsync from "@/platform/local-storage-async";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { readValidatedJson } from "@/storage/validated-storage";

export const CHANGES_PREFERENCES_STORAGE_KEY = "@byspace:changes-preferences";
export const CHANGES_PREFERENCES_QUERY_KEY = ["changes-preferences"];

const changesPreferencesSchema = z.strictObject({
  layout: z.enum(["unified", "split"]).optional(),
  desktopTreeVisible: z.boolean().optional(),
  wrapLines: z.boolean().optional(),
  hideWhitespace: z.boolean().optional(),
  inlineDiff: z.boolean().optional(),
  commitsCollapsed: z.boolean().optional(),
});

export interface ChangesPreferences {
  layout: "unified" | "split";
  desktopTreeVisible: boolean;
  wrapLines: boolean;
  hideWhitespace: boolean;
  inlineDiff: boolean;
  commitsCollapsed: boolean;
}

export const DEFAULT_CHANGES_PREFERENCES: ChangesPreferences = {
  layout: "unified",
  desktopTreeVisible: false,
  wrapLines: false,
  hideWhitespace: false,
  inlineDiff: false,
  commitsCollapsed: true,
};

export interface KeyValueStorage {
  getItem(key: string): Promise<string | null>;
  setItem(key: string, value: string): Promise<void>;
  removeItem(key: string): Promise<void>;
}

export async function loadChangesPreferencesFromStorage(
  storage: KeyValueStorage,
): Promise<ChangesPreferences> {
  const stored = await readValidatedJson(
    storage,
    CHANGES_PREFERENCES_STORAGE_KEY,
    changesPreferencesSchema,
  );
  if (stored) {
    return { ...DEFAULT_CHANGES_PREFERENCES, ...stored };
  }

  const next = { ...DEFAULT_CHANGES_PREFERENCES };
  await storage.setItem(CHANGES_PREFERENCES_STORAGE_KEY, JSON.stringify(next));
  return next;
}

export async function saveChangesPreferences(input: {
  queryClient: QueryClient;
  updates: Partial<ChangesPreferences>;
  storage: KeyValueStorage;
}): Promise<void> {
  const prev =
    input.queryClient.getQueryData<ChangesPreferences>(CHANGES_PREFERENCES_QUERY_KEY) ??
    DEFAULT_CHANGES_PREFERENCES;
  const next = { ...prev, ...input.updates };
  input.queryClient.setQueryData<ChangesPreferences>(CHANGES_PREFERENCES_QUERY_KEY, next);
  await input.storage.setItem(CHANGES_PREFERENCES_STORAGE_KEY, JSON.stringify(next));
}

const productionStorage: KeyValueStorage = localStorageAsync;

export interface UseChangesPreferencesReturn {
  preferences: ChangesPreferences;
  isLoading: boolean;
  updatePreferences: (updates: Partial<ChangesPreferences>) => Promise<void>;
}

export function useChangesPreferences(): UseChangesPreferencesReturn {
  const queryClient = useQueryClient();
  const { data, isPending } = useQuery({
    queryKey: CHANGES_PREFERENCES_QUERY_KEY,
    queryFn: () => loadChangesPreferencesFromStorage(productionStorage),
    staleTime: Infinity,
    gcTime: Infinity,
  });

  const updatePreferences = useCallback(
    async (updates: Partial<ChangesPreferences>) => {
      await saveChangesPreferences({
        queryClient,
        updates,
        storage: productionStorage,
      });
    },
    [queryClient],
  );

  return {
    preferences: data ?? DEFAULT_CHANGES_PREFERENCES,
    isLoading: isPending,
    updatePreferences,
  };
}
