import { create } from "zustand";

interface ExplorerRevealState {
  pathByStateKey: Record<string, string | undefined>;
  request: (stateKey: string, path: string) => void;
  consume: (stateKey: string) => void;
}

/**
 * Carries an entry path from "Reveal in Files" to the Files tree so the tree can scroll the row
 * into view once the Files tab is visible and the ancestors have expanded.
 */
export const useExplorerRevealStore = create<ExplorerRevealState>((set) => ({
  pathByStateKey: {},
  request: (stateKey, path) =>
    set((state) => ({ pathByStateKey: { ...state.pathByStateKey, [stateKey]: path } })),
  consume: (stateKey) =>
    set((state) => {
      const next = { ...state.pathByStateKey };
      delete next[stateKey];
      return { pathByStateKey: next };
    }),
}));
