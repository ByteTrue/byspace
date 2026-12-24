import { useTranslation } from "react-i18next";
import { classifyArchiveAgentFailure } from "@/agent-archive/failure";
import type { BulkCloseArchiveFailure } from "@/screens/workspace/workspace-bulk-close";
import type { ToastApi } from "@/widgets/toast-host";
import { Button } from "@/ui/button";

export interface BulkCloseFailureTarget {
  serverId: string;
  workspaceId: string;
}

export function bulkCloseArchiveFailureToastId(target: BulkCloseFailureTarget): string {
  return `workspace-bulk-close-failure:${target.serverId}:${target.workspaceId}`;
}

function bulkCloseFailureDetailKey(failure: BulkCloseArchiveFailure): string {
  if (failure.kind === "omitted") {
    return "workspace.tabs.toasts.bulkArchiveFailed";
  }
  if (failure.kind === "connection") {
    return "agentArchive.failure.connection";
  }
  return `agentArchive.failure.${classifyArchiveAgentFailure(failure.error)}`;
}

export interface BulkCloseFailureToastContentProps {
  failureCount: number;
  failure: BulkCloseArchiveFailure;
  onRetry: () => void;
}

export function BulkCloseFailureToastContent({
  failureCount,
  failure,
  onRetry,
}: BulkCloseFailureToastContentProps) {
  const { t } = useTranslation();
  return (
    <div className="flex max-w-full items-center gap-3">
      <div className="min-w-0">
        <div className="font-medium">
          {t("workspace.tabs.toasts.bulkArchiveFailedTitle", { count: failureCount })}
        </div>
        <div>{t(bulkCloseFailureDetailKey(failure))}</div>
      </div>
      <Button variant="outline" size="sm" onClick={onRetry}>
        {t("common.actions.retry")}
      </Button>
    </div>
  );
}

export interface ShowBulkCloseFailureToastInput {
  toast: Pick<ToastApi, "show">;
  target: BulkCloseFailureTarget;
  failureCount: number;
  failure: BulkCloseArchiveFailure;
  onRetry: () => void;
}

export function showBulkCloseFailureToast(input: ShowBulkCloseFailureToastInput): void {
  input.toast.show(
    <BulkCloseFailureToastContent
      failureCount={input.failureCount}
      failure={input.failure}
      onRetry={input.onRetry}
    />,
    {
      id: bulkCloseArchiveFailureToastId(input.target),
      variant: "error",
      durationMs: null,
      testID: "workspace-bulk-close-failure-toast",
    },
  );
}
