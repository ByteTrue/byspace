import { useCallback } from "react";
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
            } catch {
              // The archive mutation already rolled back its optimistic update and showed the
              // persistent failure toast with Retry.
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
