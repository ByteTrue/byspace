import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";

import type { ListTerminalsPayload } from "@/screens/workspace/terminals/state";
import { Button } from "@/ui/button";

export function TerminalLossNotice({
  data,
  connected,
  pending,
  onCreate,
}: {
  data: ListTerminalsPayload | undefined;
  connected: boolean;
  pending: boolean;
  onCreate: () => void;
}) {
  const { t } = useTranslation();
  const [dismissed, setDismissed] = useState<Set<string>>(() => new Set());
  const lostTerminal = data?.lostTerminals?.find((tab) => !dismissed.has(tab.id));
  const dismiss = useCallback(() => {
    if (lostTerminal) setDismissed((previous) => new Set(previous).add(lostTerminal.id));
  }, [lostTerminal]);
  const create = useCallback(() => onCreate(), [onCreate]);
  if (!lostTerminal) return null;
  return (
    <div
      role="alert"
      className="flex flex-wrap items-center gap-2 border-b bg-muted px-3 py-2 text-sm"
    >
      <span className="min-w-0 flex-1 break-words">
        {t("workspace.terminal.sessionLost", { name: lostTerminal.name })}{" "}
        {lostTerminal.cleanupPending && t("workspace.terminal.cleanupPending")}
      </span>
      <Button size="sm" variant="secondary" disabled={!connected || pending} onClick={create}>
        {t("workspace.tabs.actions.newTerminal")}
      </Button>
      <Button size="sm" variant="ghost" onClick={dismiss}>
        {t("common.actions.dismiss")}
      </Button>
    </div>
  );
}
