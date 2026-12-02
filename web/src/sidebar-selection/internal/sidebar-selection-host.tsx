import { useCallback, useEffect, useRef } from "react";
import { useToast } from "@/contexts/toast-context";
import { useKeyboardActionHandler } from "@/hooks/use-keyboard-action-handler";
import type { SidebarWorkspaceEntry } from "@/sidebar/use-sidebar-workspaces-list";
import type { KeyboardActionId } from "@/keyboard/keyboard-action-dispatcher";
import { useActiveWorkspaceSelection } from "@/stores/navigation-active-workspace-store";
import { archiveSelectedWorkspaces, createDefaultBulkArchiveDeps } from "./archive-selected";
import {
  useIsSidebarSelectionMode,
  useSidebarSelectionArchiving,
  useSidebarSelectionCount,
  useSidebarSelectionStore,
} from "./selection-store";
import { WorkspaceSelectionToast } from "./workspace-selection-toast";

const WORKSPACE_ARCHIVE_ACTIONS: readonly KeyboardActionId[] = ["workspace.archive"];

export function SidebarSelectionHost({
  active = true,
  workspaceEntriesByKey,
}: {
  active?: boolean;
  workspaceEntriesByKey: ReadonlyMap<string, SidebarWorkspaceEntry>;
}) {
  const toast = useToast();
  const activeWorkspaceSelection = useActiveWorkspaceSelection();
  const selectionMode = useIsSidebarSelectionMode();
  const selectedCount = useSidebarSelectionCount();
  const isArchiving = useSidebarSelectionArchiving();

  const entriesRef = useRef(workspaceEntriesByKey);
  entriesRef.current = workspaceEntriesByKey;
  const activeSelectionRef = useRef(activeWorkspaceSelection);
  activeSelectionRef.current = activeWorkspaceSelection;
  const archiveAttemptRef = useRef(0);

  useEffect(() => {
    if (!selectionMode) return;
    useSidebarSelectionStore.getState().reconcile(new Set(workspaceEntriesByKey.keys()));
  }, [selectionMode, workspaceEntriesByKey]);

  useEffect(() => {
    if (active) return;
    const state = useSidebarSelectionStore.getState();
    if (state.active && !state.isArchiving) {
      state.exit();
    }
  }, [active]);

  const handleExit = useCallback(() => {
    const state = useSidebarSelectionStore.getState();
    if (state.isArchiving) return;
    state.exit();
  }, []);

  const handleArchiveSelected = useCallback(() => {
    const store = useSidebarSelectionStore.getState();
    if (!store.active || store.isArchiving || store.selectedKeys.size === 0) return;

    const entries: SidebarWorkspaceEntry[] = [];
    for (const key of store.selectedKeys) {
      const entry = entriesRef.current.get(key);
      if (entry && entry.archivingAt === null) {
        entries.push(entry);
      }
    }
    if (entries.length === 0) {
      store.exit();
      return;
    }

    const attemptId = archiveAttemptRef.current + 1;
    archiveAttemptRef.current = attemptId;
    store.setArchiving(true);
    void archiveSelectedWorkspaces({
      workspaces: entries,
      toast,
      onArchiveStarted: () => {
        useSidebarSelectionStore.getState().exit();
      },
      deps: createDefaultBulkArchiveDeps(() => activeSelectionRef.current),
    }).finally(() => {
      if (archiveAttemptRef.current !== attemptId) return;
      const current = useSidebarSelectionStore.getState();
      if (current.isArchiving) {
        current.setArchiving(false);
      }
    });
  }, [toast]);

  useEffect(() => {
    if (!selectionMode || !active || typeof document === "undefined") return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      event.preventDefault();
      handleExit();
    }
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [active, handleExit, selectionMode]);

  useKeyboardActionHandler({
    handlerId: "sidebar-selection-archive",
    actions: WORKSPACE_ARCHIVE_ACTIONS,
    enabled: selectionMode && active,
    priority: 10,
    handle: () => {
      handleArchiveSelected();
      return true;
    },
  });

  if (!selectionMode || !active) return null;

  return (
    <div className="shrink-0 px-2 pb-2" data-testid="workspace-selection-toast">
      <div className="rounded-xl border border-sidebar-border bg-popover px-3 py-2 text-popover-foreground shadow-md">
        <WorkspaceSelectionToast
          selectedCount={selectedCount}
          isArchiving={isArchiving}
          onArchive={handleArchiveSelected}
          onExit={handleExit}
        />
      </div>
    </div>
  );
}
