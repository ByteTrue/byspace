import { useEffect } from "react";
import { useStableEvent } from "@/lib/use-stable-event";
import { usePanelStore } from "@/stores/panel-store";
import { useCompactCloseRequest } from "@/app/use-compact-close-request";
import type { CompactExplorerSidebarHostModel } from "@/app/compact-explorer-sidebar-host-state";

const leftPanel = '[data-mobile="true"][data-sidebar="sidebar"]';
const rightPanel = '[data-testid="compact-explorer-sidebar"]';

function ownsGesture(element: Element) {
  if (
    element.closest(
      'input,textarea,select,[contenteditable],pre,[data-testid="terminal-surface"],.cm-editor,[role="slider"],[role="menu"],[role="listbox"]',
    )
  )
    return true;
  for (let node: Element | null = element; node; node = node.parentElement) {
    if (node.scrollWidth > node.clientWidth && /auto|scroll/.test(getComputedStyle(node).overflowX))
      return true;
  }
  return !window.getSelection()?.isCollapsed;
}

export function useCompactPanelSwipe(model: CompactExplorerSidebarHostModel | null) {
  const panel = usePanelStore((state) => state.mobilePanel.target);
  const close = usePanelStore((state) => state.showMobileAgent);
  const workspaceKey = model?.persistenceKey;
  const openExplorer = useStableEvent(() => {
    if (!model?.workspaceRoot) return;
    usePanelStore.getState().openCompactFileExplorer({
      serverId: model.serverId,
      cwd: model.workspaceRoot,
      isGit: model.isGit,
    });
  });
  useCompactCloseRequest(!!workspaceKey && panel !== "agent", close);
  useEffect(() => {
    if (!workspaceKey) return;
    let origin: Touch | undefined;
    function cancel() {
      origin = undefined;
    }
    function start(event: TouchEvent) {
      cancel();
      const touch = event.touches[0];
      if (event.touches.length !== 1 || !touch || !(event.target instanceof Element)) return;
      // Leave both physical edges to OS Back. Passive observation keeps scroll native.
      const inset = Math.min(touch.clientX, window.innerWidth - touch.clientX);
      if (inset < 24 || inset > 56 || ownsGesture(event.target)) return;
      const dialog = event.target.closest('[role="dialog"],[role="alertdialog"]');
      if (
        panel === "agent"
          ? dialog
          : !dialog?.matches(panel === "agent-list" ? leftPanel : rightPanel)
      )
        return;
      origin = touch;
    }
    function move(event: TouchEvent) {
      const touch = event.touches[0];
      if (!origin || !touch) return;
      const dy = Math.abs(touch.clientY - origin.clientY);
      if (dy > 10 && dy >= Math.abs(touch.clientX - origin.clientX)) cancel();
    }
    function end(event: TouchEvent) {
      const touch = event.changedTouches[0];
      const first = origin;
      cancel();
      if (!first || !touch || first.identifier !== touch.identifier) return;
      const dx = touch.clientX - first.clientX;
      if (Math.abs(dx) < 64 || Math.abs(dx) < 2 * Math.abs(touch.clientY - first.clientY)) return;
      const fromLeft = first.clientX < window.innerWidth / 2;
      const movingRight = dx > 0;
      if (fromLeft !== movingRight) return;
      if ((panel === "agent-list" && dx < 0) || (panel === "file-explorer" && dx > 0)) close();
      if (panel !== "agent") return;
      if (movingRight) usePanelStore.getState().showMobileAgentList();
      else openExplorer();
    }
    const options = { passive: true, capture: true };
    document.addEventListener("touchstart", start, options);
    document.addEventListener("touchmove", move, options);
    document.addEventListener("touchend", end, options);
    document.addEventListener("touchcancel", cancel, options);
    return () => {
      document.removeEventListener("touchstart", start, options);
      document.removeEventListener("touchmove", move, options);
      document.removeEventListener("touchend", end, options);
      document.removeEventListener("touchcancel", cancel, options);
    };
  }, [workspaceKey, panel, close, openExplorer]);
}
