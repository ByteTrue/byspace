import { create } from "zustand";

interface FileFilterState {
  queryByStateKey: Record<string, string>;
  setQuery: (stateKey: string, query: string) => void;
  clearQuery: (stateKey: string) => void;
}

export const useFileFilterStore = create<FileFilterState>((set) => ({
  queryByStateKey: {},
  setQuery: (stateKey, query) =>
    set((state) => {
      if (!stateKey) return state;
      if (state.queryByStateKey[stateKey] === query) return state;
      if (!query) {
        if (!(stateKey in state.queryByStateKey)) return state;
        const { [stateKey]: _removed, ...rest } = state.queryByStateKey;
        return { queryByStateKey: rest };
      }
      return {
        queryByStateKey: {
          ...state.queryByStateKey,
          [stateKey]: query,
        },
      };
    }),
  clearQuery: (stateKey) =>
    set((state) => {
      if (!stateKey || !(stateKey in state.queryByStateKey)) return state;
      const { [stateKey]: _removed, ...rest } = state.queryByStateKey;
      return { queryByStateKey: rest };
    }),
}));

export function selectFileFilterQuery(state: FileFilterState, stateKey: string): string {
  if (!stateKey) return "";
  return state.queryByStateKey[stateKey] ?? "";
}
