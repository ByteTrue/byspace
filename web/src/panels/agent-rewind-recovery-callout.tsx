import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import type { AgentRewindRecovery } from "@/protocol/agent-types";
import { toErrorMessage } from "@/lib/error-messages";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";

export function AgentRewindRecoveryCallout({
  serverId,
  agentId,
  recovery,
}: {
  serverId: string;
  agentId: string;
  recovery: AgentRewindRecovery;
}) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId)?.agent;
  const isConnected = useHostRuntimeIsConnected(serverId);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const check = useCallback(() => {
    if (!connection || !isConnected || busy) return;
    setBusy(true);
    setError(null);
    void connection
      .resolveAgentRewind(agentId, recovery)
      .catch((cause: unknown) => {
        setError(toErrorMessage(cause));
      })
      .finally(() => setBusy(false));
  }, [agentId, connection, isConnected, busy, recovery]);

  return (
    <div className="mx-auto w-full max-w-[820px] px-4 pt-2" data-testid="agent-rewind-recovery">
      <Alert>
        <AlertTitle>{t("agentPanel.rewindRecovery.title")}</AlertTitle>
        <AlertDescription>
          <span>
            {t("agentPanel.rewindRecovery.conversation")} ·{" "}
            {t(`agentPanel.rewindRecovery.${recovery.conversation}`)} —{" "}
            {t("agentPanel.rewindRecovery.files")} ·{" "}
            {t(`agentPanel.rewindRecovery.${recovery.files}`)}
          </span>
          {!recovery.saved ? <span>{t("agentPanel.rewindRecovery.unsaved")}</span> : null}
          <span>{t("agentPanel.rewindRecovery.hint")}</span>
          {error ? (
            <span role="alert" className="text-status-danger">
              {error}
            </span>
          ) : null}
          <Button
            size="sm"
            variant="outline"
            onClick={check}
            disabled={!connection || !isConnected || busy}
          >
            {recovery.saved && recovery.files !== "unknown"
              ? t("agentPanel.rewindRecovery.action")
              : t("agentPanel.rewindRecovery.check")}
          </Button>
        </AlertDescription>
      </Alert>
    </div>
  );
}
