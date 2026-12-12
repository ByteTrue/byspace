import { useCallback, useEffect, useMemo, useRef } from "react";

export interface CompactWorkspaceActionQueue {
  enqueue: (action: () => void) => void;
  complete: () => void;
  cancel: () => void;
}

interface CompactWorkspaceActionQueueInput {
  isMobile: boolean;
  serverId: string;
  workspaceId: string;
}

export function useCompactWorkspaceActionQueue({
  isMobile,
  serverId,
  workspaceId,
}: CompactWorkspaceActionQueueInput): CompactWorkspaceActionQueue {
  const pendingRef = useRef<(() => void) | null>(null);
  const enqueue = useCallback((action: () => void) => {
    pendingRef.current = action;
  }, []);
  const cancel = useCallback(() => {
    pendingRef.current = null;
  }, []);
  const complete = useCallback(() => {
    const action = pendingRef.current;
    pendingRef.current = null;
    action?.();
  }, []);
  useEffect(() => cancel, [cancel, serverId, workspaceId]);
  // A breakpoint replaces the header before its closing drawer releases focus.
  useEffect(() => {
    if (!isMobile) complete();
  }, [isMobile, complete]);
  return useMemo(() => ({ enqueue, complete, cancel }), [enqueue, complete, cancel]);
}
