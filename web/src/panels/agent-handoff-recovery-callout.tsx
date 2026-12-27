import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import type { AgentHandoffRecovery } from "@/protocol/agent-types";
import { toErrorMessage } from "@/lib/error-messages";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { confirmDialog } from "@/utils/confirm-dialog";
import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";

export function AgentHandoffRecoveryCallout({
  serverId,
  agentId,
  recovery,
}: {
  serverId: string;
  agentId: string;
  recovery: AgentHandoffRecovery;
}) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId)?.agent ?? null;
  const isConnected = useHostRuntimeIsConnected(serverId);
  const [isResolving, setIsResolving] = useState(false);
  const [resolveError, setResolveError] = useState<string | null>(null);

  const handleContinue = useCallback(async () => {
    if (!connection || !isConnected || isResolving) return;
    const confirmed = await confirmDialog({
      title: t("agentPanel.handoffRecovery.confirmTitle"),
      message: t("agentPanel.handoffRecovery.confirmMessage"),
      confirmLabel: t("agentPanel.handoffRecovery.action"),
      cancelLabel: t("common.actions.cancel"),
    });
    if (!confirmed) return;
    setIsResolving(true);
    setResolveError(null);
    try {
      await connection.resolveAgentHandoff(agentId, recovery);
    } catch (error) {
      setResolveError(toErrorMessage(error));
      setIsResolving(false);
    }
  }, [agentId, connection, isConnected, isResolving, recovery, t]);

  const onContinueClick = useCallback(() => {
    void handleContinue();
  }, [handleContinue]);

  return (
    <div className="mx-auto w-full max-w-[820px] px-4 pt-2" data-testid="agent-handoff-recovery">
      <Alert>
        <AlertTitle>{t("agentPanel.handoffRecovery.title")}</AlertTitle>
        <AlertDescription>
          <span className="block">{t("agentPanel.handoffRecovery.description")}</span>
          <span
            className="mt-1 block font-mono text-xs break-all"
            data-testid="agent-handoff-recovery-identity"
          >
            {t("agentPanel.handoffRecovery.identity", {
              provider: recovery.provider,
              sessionId: recovery.sessionId,
              attemptId: recovery.attemptId,
            })}
          </span>
        </AlertDescription>
        <AlertAction>
          <Button
            size="sm"
            variant="outline"
            onClick={onContinueClick}
            disabled={!isConnected || isResolving}
            data-testid="agent-handoff-recovery-action"
          >
            {isResolving ? <Spinner data-icon="inline-start" /> : null}
            {isResolving
              ? t("agentPanel.handoffRecovery.resolving")
              : t("agentPanel.handoffRecovery.action")}
          </Button>
        </AlertAction>
      </Alert>
      {resolveError ? (
        <span
          className="text-center text-sm text-status-danger"
          data-testid="agent-handoff-recovery-error"
        >
          {t("agentPanel.handoffRecovery.failed")} {resolveError}
        </span>
      ) : null}
    </div>
  );
}
