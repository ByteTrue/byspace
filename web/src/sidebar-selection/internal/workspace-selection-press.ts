import { useCallback, type MouseEvent } from "react";
import { readPressModifiers } from "@/keyboard/press-modifiers";
import { useSidebarSelectionStore } from "./selection-store";

interface WorkspaceSelectionPressInput {
  workspaceKey: string;
  onNavigate: () => void;
}

export function useWorkspaceSelectionPress({
  workspaceKey,
  onNavigate,
}: WorkspaceSelectionPressInput) {
  const handlePress = useCallback(
    (event: MouseEvent<HTMLElement>) => {
      const modifiers = readPressModifiers(event);
      const store = useSidebarSelectionStore.getState();
      if (!store.active && !modifiers.shift && !modifiers.mod) {
        onNavigate();
        return;
      }
      event.preventDefault();
      store.pressWorkspace(workspaceKey, { range: modifiers.shift });
    },
    [onNavigate, workspaceKey],
  );

  return { onPress: handlePress };
}
