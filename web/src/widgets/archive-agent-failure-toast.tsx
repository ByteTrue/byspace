import { useTranslation } from "react-i18next";
import { DaemonRpcError } from "@/daemon/daemon-connection";
import type { ToastApi } from "@/widgets/toast-host";
import { Button } from "@/ui/button";

export type ArchiveAgentFailureKind =
  | "connection"
  | "chiefSession"
  | "notFound"
  | "permission"
  | "storage"
  | "unknown";

export class ArchiveAgentConnectionUnavailableError extends Error {
  constructor() {
    super("Archive agent connection unavailable");
    this.name = "ArchiveAgentConnectionUnavailableError";
  }
}

export interface ArchiveAgentTarget {
  serverId: string;
  agentId: string;
}

export function archiveAgentFailureToastId(target: ArchiveAgentTarget): string {
  return `archive-agent-failure:${target.serverId}:${target.agentId}`;
}

const STORAGE_FAILURE_PATTERN =
  /save archived agent|not a directory|permission denied|read-only file system|no space left|ENOTDIR|EACCES|EPERM|EROFS|ENOSPC/i;
const CONNECTION_FAILURE_PATTERN =
  /connection lost|disconnected|daemon connection unavailable|timed out/i;

export function classifyArchiveAgentFailure(error: unknown): ArchiveAgentFailureKind {
  if (error instanceof ArchiveAgentConnectionUnavailableError) {
    return "connection";
  }
  if (error instanceof DaemonRpcError) {
    if (/chief main session cannot be archived/i.test(error.detail)) {
      return "chiefSession";
    }
    if (/agent not found/i.test(error.detail)) {
      return "notFound";
    }
    if (error.code === "access_denied" || error.code === "permission_denied") {
      return "permission";
    }
    if (STORAGE_FAILURE_PATTERN.test(error.detail)) {
      return "storage";
    }
    if (CONNECTION_FAILURE_PATTERN.test(error.detail)) {
      return "connection";
    }
    return "unknown";
  }
  if (error instanceof Error && CONNECTION_FAILURE_PATTERN.test(error.message)) {
    return "connection";
  }
  return "unknown";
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
