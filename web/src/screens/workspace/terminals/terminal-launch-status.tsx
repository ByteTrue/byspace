import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/ui/button";
import type { TerminalLaunchState } from "./use-workspace-terminals";

export function TerminalLaunchStatus({
  state,
  visible,
  online,
  onRetry,
  onCheck,
  onOpen,
  onDismiss,
}: {
  state: TerminalLaunchState | null;
  visible: boolean;
  online: boolean;
  onRetry: () => void;
  onCheck: () => void;
  onOpen: (terminalId: string) => void;
  onDismiss: () => void;
}) {
  const { t } = useTranslation();
  if (!visible || !state || state.phase === "cancelled") return null;
  const failed = state.phase === "failed" || state.phase === "unknown" || state.phase === "denied";

  return (
    <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-2 text-sm">
      <span role={failed ? "alert" : "status"}>
        {t(`workspace.terminal.launch.${state.phase}`)}
      </span>
      {state.phase === "failed" ? (
        <Button variant="outline" size="sm" onClick={onRetry}>
          {t("workspace.terminal.launch.retry")}
        </Button>
      ) : null}
      {state.phase === "unknown" ? (
        <>
          <Button variant="outline" size="sm" disabled={!online} onClick={onCheck}>
            {t("workspace.terminal.launch.check")}
          </Button>
          {state.terminals.map((terminal) => (
            <OpenExistingTerminal
              key={terminal.id}
              id={terminal.id}
              label={t("workspace.terminal.launch.open", {
                name: terminal.title || terminal.name,
                id: terminal.id,
              })}
              disabled={!online}
              onOpen={onOpen}
            />
          ))}
        </>
      ) : null}
      <Button variant="ghost" size="sm" onClick={onDismiss}>
        {t(failed ? "workspace.terminal.launch.dismiss" : "workspace.terminal.launch.cancel")}
      </Button>
    </div>
  );
}

function OpenExistingTerminal({
  id,
  label,
  disabled,
  onOpen,
}: {
  id: string;
  label: string;
  disabled: boolean;
  onOpen: (terminalId: string) => void;
}) {
  const open = useCallback(() => onOpen(id), [id, onOpen]);
  return (
    <Button variant="outline" size="sm" disabled={disabled} onClick={open}>
      {label}
    </Button>
  );
}
