import { create } from "zustand";
import {
  enterWorkspaceSelection,
  exitWorkspaceSelection,
  INITIAL_WORKSPACE_SELECTION_STATE,
  reconcileWorkspaceSelection,
  selectWorkspaceRange,
  toggleWorkspaceSelection,
  type WorkspaceSelectionState,
} from "./selection-state";

type VisibleKeysReader = () => readonly string[];

function readDomVisibleWorkspaceKeys(): readonly string[] {
  if (typeof document === "undefined") return [];
  return Array.from(
    document.querySelectorAll<HTMLElement>("[data-sidebar-workspace-key]"),
    (el) => el.dataset.sidebarWorkspaceKey ?? "",
  ).filter(Boolean);
}

let visibleKeysReader: VisibleKeysReader = readDomVisibleWorkspaceKeys;

export function registerSidebarVisibleWorkspaceKeysReader(reader: VisibleKeysReader): () => void {
  visibleKeysReader = reader;
  return () => {
    if (visibleKeysReader === reader) {
      visibleKeysReader = readDomVisibleWorkspaceKeys;
    }
  };
}

interface SidebarSelectionStoreState extends WorkspaceSelectionState {
  isArchiving: boolean;
  enter: (workspaceKey: string) => void;
  pressWorkspace: (workspaceKey: string, options: { range: boolean }) => void;
  reconcile: (availableKeys: ReadonlySet<string>) => void;
  setArchiving: (archiving: boolean) => void;
  exit: () => void;
}

export const useSidebarSelectionStore = create<SidebarSelectionStoreState>((set) => ({
  ...INITIAL_WORKSPACE_SELECTION_STATE,
  isArchiving: false,
  enter: (workspaceKey) =>
    set(() => ({
      ...enterWorkspaceSelection(workspaceKey),
      isArchiving: false,
    })),
  pressWorkspace: (workspaceKey, { range }) =>
    set((state) => {
      if (state.isArchiving) return state;
      const next = range
        ? selectWorkspaceRange(state, workspaceKey, visibleKeysReader())
        : toggleWorkspaceSelection(state, workspaceKey);
      return next === state ? state : { ...next };
    }),
  reconcile: (availableKeys) =>
    set((state) => {
      const next = reconcileWorkspaceSelection(state, availableKeys);
      return next === state ? state : { ...next };
    }),
  setArchiving: (isArchiving) => set({ isArchiving }),
  exit: () =>
    set((state) =>
      state.active || state.isArchiving
        ? { ...exitWorkspaceSelection(), isArchiving: false }
        : state,
    ),
}));

export function useIsSidebarSelectionMode(): boolean {
  return useSidebarSelectionStore((state) => state.active);
}

export function useIsWorkspaceBulkSelected(workspaceKey: string): boolean {
  return useSidebarSelectionStore((state) => state.active && state.selectedKeys.has(workspaceKey));
}

export function useSidebarSelectionCount(): number {
  return useSidebarSelectionStore((state) => (state.active ? state.selectedKeys.size : 0));
}

export function useSidebarSelectionArchiving(): boolean {
  return useSidebarSelectionStore((state) => state.isArchiving);
}
