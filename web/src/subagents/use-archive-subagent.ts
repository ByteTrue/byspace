import { useCallback } from "react";
import { useToast } from "@/contexts/toast-context";
import {
  archiveAgentFailureToastId,
  showArchiveAgentFailureToast,
  type ArchiveAgentTarget,
} from "@/widgets/archive-agent-failure-toast";
import { useArchiveAgent } from "@/hooks/use-archive-agent";
import { useSessionStore } from "@/stores/session-store";
import { confirmDialog } from "@/utils/confirm-dialog";
import { requestArchiveSubagent, type ResolveArchiveSubagentDialogInput } from "./archive-subagent";

export { resolveArchiveSubagentDialog, requestArchiveSubagent } from "./archive-subagent";
export type {
  ArchiveSubagentDeps,
  RequestArchiveSubagentInput,
  ResolveArchiveSubagentDialogInput,
} from "./archive-subagent";

export interface UseArchiveSubagentInput {
  serverId: string;
}

export function useArchiveSubagent(input: UseArchiveSubagentInput): (subagentId: string) => void {
  const { archiveAgent } = useArchiveAgent();
  const { serverId } = input;
  const toast = useToast();
  const retryArchive = useCallback(
    (target: ArchiveAgentTarget, failureToastId: string) => {
      toast.dismiss(failureToastId);
      void archiveAgent(target).catch(() => undefined);
    },
    [archiveAgent, toast],
  );

  return useCallback(
    (subagentId: string) => {
      const target = { serverId, agentId: subagentId };
      const failureToastId = archiveAgentFailureToastId(target);
      void requestArchiveSubagent(
        { serverId, subagentId },
        {
          getSubagent: (id): ResolveArchiveSubagentDialogInput | undefined =>
            useSessionStore.getState().sessions[serverId]?.agents?.get(id),
          confirm: confirmDialog,
          archiveAgent: (archiveInput) => archiveAgent(archiveInput, { reportError: false }),
          reportError: (error) => {
            showArchiveAgentFailureToast({
              toast,
              target,
              error,
              onRetry: () => retryArchive(target, failureToastId),
            });
          },
        },
      );
    },
    [archiveAgent, retryArchive, serverId, toast],
  );
}
