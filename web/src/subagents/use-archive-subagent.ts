import { useCallback } from "react";
import { ArchiveAgentFailureReportedError } from "@/agent-archive/failure";
import { useToast } from "@/contexts/toast-context";
import { useArchiveAgent } from "@/hooks/use-archive-agent";
import { i18n } from "@/i18n/i18next";
import { useSessionStore } from "@/stores/session-store";
import { confirmDialog } from "@/utils/confirm-dialog";
import { archiveAgentFailureToastId } from "@/widgets/archive-agent-failure-toast";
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

  return useCallback(
    (subagentId: string) => {
      void requestArchiveSubagent(
        { serverId, subagentId },
        {
          getSubagent: (id): ResolveArchiveSubagentDialogInput | undefined =>
            useSessionStore.getState().sessions[serverId]?.agents?.get(id),
          confirm: confirmDialog,
          archiveAgent: async (archiveInput) => {
            try {
              await archiveAgent(archiveInput);
            } catch (error) {
              // Only a failure that already reached the mutation's retryable toast is handled.
              // Anything else stays unhandled so the operation-level fallback reports it.
              if (error instanceof ArchiveAgentFailureReportedError) {
                return;
              }
              throw error;
            }
          },
        },
      ).catch(() => {
        toast.show(i18n.t("common.errors.unexpected"), {
          id: archiveAgentFailureToastId({ serverId, agentId: subagentId }),
          variant: "error",
          durationMs: null,
        });
      });
    },
    [archiveAgent, serverId, toast],
  );
}
