import { useCallback, useEffect, useMemo, useRef } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type {
  AgentSkillSelection,
  AgentSkillsSaveResult,
  AgentSkillsStatus,
  AgentSkillTargets,
} from "@/protocol/messages";
import { useToast } from "@/contexts/toast-context";
import { useFetchQuery } from "@/data/query";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";

export function useAgentSkills(serverId: string) {
  const { t } = useTranslation();
  const toast = useToast();
  const queryClient = useQueryClient();
  const connection = useHostRuntimeConnection(serverId);
  const connected = useHostRuntimeIsConnected(serverId);
  const queryKey = useMemo(() => ["host", serverId, "agent-skills"] as const, [serverId]);
  const reportedQueryError = useRef<Error | null>(null);
  const report = useCallback(
    (message: string, error: Error) => {
      console.error(`[Agent skills: ${serverId}]`, error);
      toast.error(message);
    },
    [serverId, toast],
  );
  const query = useFetchQuery<AgentSkillsStatus, Error>({
    queryKey,
    queryFn: () => {
      if (!connection) throw new Error(t("settings.host.skills.unavailable"));
      return connection.getAgentSkillsStatus();
    },
    enabled: connection !== null,
    retry: false,
    dataShape: "value",
    staleTimeMs: 0,
  });
  useEffect(() => {
    if (!query.error || query.error === reportedQueryError.current) return;
    reportedQueryError.current = query.error;
    report(t("settings.host.skills.statusFailed"), query.error);
  }, [query.error, report, t]);
  const setStatus = useCallback(
    (status: AgentSkillsStatus) => queryClient.setQueryData(queryKey, status),
    [queryClient, queryKey],
  );
  const repairToastId = `agent-skills-repair:${serverId}`;
  const reconcile = useMutation({
    onMutate: () => toast.dismiss(repairToastId),
    mutationFn: async () => {
      if (!connection) throw new Error(t("settings.host.skills.unavailable"));
      return connection.reconcileAgentSkills();
    },
    onSuccess: (status) => {
      setStatus(status);
      // Reconcile returns the refreshed status even when a path blocks the repair.
      const detail =
        "error" in status && typeof status.error === "string" ? status.error.trim() : "";
      if (detail) {
        toast.show(`${t("settings.host.skills.updateFailed")} ${detail}`, {
          id: repairToastId,
          variant: "error",
          durationMs: null,
        });
      }
    },
    onError: (error: Error) => report(t("settings.host.skills.updateFailed"), error),
  });
  const uninstall = useMutation({
    mutationFn: async () => {
      if (!connection) throw new Error(t("settings.host.skills.unavailable"));
      return connection.uninstallAgentSkills();
    },
    onSuccess: setStatus,
    onError: (error: Error) => report(t("settings.host.skills.uninstallFailed"), error),
  });
  const save = useMutation<
    AgentSkillsSaveResult,
    Error,
    {
      selection: AgentSkillSelection;
      targets: AgentSkillTargets;
      confirmedRemovals: readonly string[];
    }
  >({
    mutationFn: async ({ selection, targets, confirmedRemovals }) => {
      if (!connection) throw new Error(t("settings.host.skills.unavailable"));
      return connection.saveAgentSkillsSelection(selection, targets, confirmedRemovals);
    },
    onSuccess: setStatus,
    onError: (error) => report(t("settings.host.skills.saveSelectionFailed"), error),
  });
  const isWorking = reconcile.isPending || uninstall.isPending || save.isPending;
  const refetch = query.refetch;
  const reconcileAsync = reconcile.mutateAsync;
  const uninstallAsync = uninstall.mutateAsync;
  const saveAsync = save.mutateAsync;
  const refresh = useCallback(async () => {
    await refetch();
  }, [refetch]);
  const runReconcile = useCallback(async () => {
    await reconcileAsync().catch(() => undefined);
  }, [reconcileAsync]);
  const runUninstall = useCallback(async () => {
    await uninstallAsync().catch(() => undefined);
  }, [uninstallAsync]);
  const saveSelection = useCallback(
    (
      selection: AgentSkillSelection,
      targets: AgentSkillTargets,
      confirmedRemovals: readonly string[] = [],
    ) => saveAsync({ selection, targets, confirmedRemovals }),
    [saveAsync],
  );
  return {
    connected,
    status: query.data ?? null,
    isLoading: query.isLoading,
    isWorking,
    refresh,
    reconcile: runReconcile,
    uninstall: runUninstall,
    saveSelection,
  };
}
