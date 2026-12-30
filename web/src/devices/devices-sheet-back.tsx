import { useEffect } from "react";
import { useBlocker, useInRouterContext } from "react-router";

function SheetBackGuard({ onClose }: { onClose: () => void }) {
  const blocker = useBlocker(({ historyAction }) => historyAction === "POP");
  useEffect(() => {
    if (blocker.state !== "blocked") return;
    blocker.reset();
    onClose();
  }, [blocker, onClose]);
  return null;
}

/** Browser Back dismisses the top sheet. Explicit navigation still changes Hosts. */
export function DevicesSheetBack({ onClose }: { onClose: () => void }) {
  return useInRouterContext() ? <SheetBackGuard onClose={onClose} /> : null;
}
