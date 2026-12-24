import { useTranslation } from "react-i18next";
import { classifyArchiveAgentFailure } from "@/agent-archive/failure";
import type { BulkCloseArchiveFailure } from "@/screens/workspace/workspace-bulk-close";
import type { ToastApi } from "@/widgets/toast-host";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";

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
  isRetrying?: boolean;
  onRetry: () => void;
}

export function BulkCloseFailureToastContent({
  failureCount,
  failure,
  isRetrying = false,
  onRetry,
}: BulkCloseFailureToastContentProps) {
  const { t } = useTranslation();
  return (
    <div className="flex max-w-full items-center gap-3" aria-busy={isRetrying || undefined}>
      <div className="min-w-0">
        <div className="font-medium">
          {t("workspace.tabs.toasts.bulkArchiveFailedTitle", { count: failureCount })}
        </div>
        <div>{t(bulkCloseFailureDetailKey(failure))}</div>
      </div>
      <Button variant="outline" size="sm" onClick={onRetry} disabled={isRetrying}>
        {isRetrying ? <Spinner data-icon="inline-start" /> : null}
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
  isRetrying?: boolean;
  onRetry: () => void;
}

export function showBulkCloseFailureToast(input: ShowBulkCloseFailureToastInput): void {
  input.toast.show(
    <BulkCloseFailureToastContent
      failureCount={input.failureCount}
      failure={input.failure}
      isRetrying={input.isRetrying}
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
