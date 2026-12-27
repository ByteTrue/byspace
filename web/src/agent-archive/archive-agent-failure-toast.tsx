import { useTranslation } from "react-i18next";
import { i18n } from "@/i18n/i18next";
import { classifyArchiveAgentFailure, type ArchiveAgentFailureKind } from "@/agent-archive/failure";
import type { ToastApi } from "@/widgets/toast-host";
import { Button } from "@/ui/button";

export interface ArchiveAgentTarget {
  serverId: string;
  agentId: string;
}

export function archiveAgentFailureToastId(target: ArchiveAgentTarget): string {
  return `archive-agent-failure:${target.serverId}:${target.agentId}`;
}

export function ArchiveAgentFailureToastContent({
  failure,
  onRetry,
}: {
  failure: ArchiveAgentFailureKind;
  onRetry: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex max-w-full items-center gap-3">
      <div className="min-w-0">
        <div className="font-medium">{t("agentArchive.failure.title")}</div>
        <div>{t(`agentArchive.failure.${failure}`)}</div>
      </div>
      <Button variant="outline" size="sm" onClick={onRetry}>
        {t("common.actions.retry")}
      </Button>
    </div>
  );
}

export function showUnexpectedArchiveError(
  toast: Pick<ToastApi, "show">,
  target: ArchiveAgentTarget,
): void {
  toast.show(i18n.t("common.errors.unexpected"), {
    id: archiveAgentFailureToastId(target),
    variant: "error",
    durationMs: null,
  });
}

export function showArchiveAgentFailureToast(input: {
  toast: Pick<ToastApi, "show">;
  target: ArchiveAgentTarget;
  error: unknown;
  onRetry: () => void;
}): void {
  input.toast.show(
    <ArchiveAgentFailureToastContent
      failure={classifyArchiveAgentFailure(input.error)}
      onRetry={input.onRetry}
    />,
    {
      id: archiveAgentFailureToastId(input.target),
      variant: "error",
      durationMs: null,
      testID: "archive-agent-failure-toast",
    },
  );
}
