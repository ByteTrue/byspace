import { useCallback, useEffect, useMemo, useRef } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { AgentProvider, ProviderSnapshotEntry } from "@getpaseo/protocol/agent-types";
import type { DaemonClient } from "@byspace/client/internal/daemon-client";
import { useRetainedPanelActive } from "@/components/retained-panel";
import { useHostRuntimeClient } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { useHostQuery } from "@/data/host-query";
import { queryClient as singletonQueryClient } from "@/data/query-client";
import {
  normalizeProvidersSnapshotCwd,
  providersSnapshotQueryKey,
  providersSnapshotQueryRoot,
  fetchProvidersSnapshot,
  refreshAndApplyProvidersSnapshot,
} from "@/data/providers-snapshot";

export {
  providersSnapshotQueryKey,
  providersSnapshotQueryRoot,
  fetchProvidersSnapshot,
  refreshAndApplyProvidersSnapshot,
};

export type ProvidersSnapshotClient = Pick<
  DaemonClient,
  "getProvidersSnapshot" | "refreshProvidersSnapshot"
>;

export type SelectorOpenRefetchDecision = "refetch-stale" | "refetch-always";

// A passive snapshot can report an installed tool before it has been asked
// for models. An explicitly empty catalog is already a completed answer.
export function missingSelectorCatalogs(
  entries: ProviderSnapshotEntry[] | undefined,
  fixedProvider?: AgentProvider | null,
): AgentProvider[] {
  return (entries ?? [])
    .filter(
      (entry) =>
        entry.enabled &&
        entry.status === "ready" &&
        entry.models == null &&
        (!fixedProvider || entry.provider === fixedProvider),
    )
    .map((entry) => entry.provider);
}

export function agentCatalogToRefresh(
  entries: ProviderSnapshotEntry[] | undefined,
  provider?: AgentProvider,
): AgentProvider | undefined {
  if (!provider || !entries?.find((entry) => entry.provider === provider)?.refreshOnAgentOpen)
    return;
  return missingSelectorCatalogs(entries, provider)[0];
}

export function selectorOpenRefetchDecision(input: {
  entries: ProviderSnapshotEntry[] | undefined;
  selectedProvider: AgentProvider | null | undefined;
  supportsBundledGoose?: boolean;
  fixedProvider?: boolean;
}): SelectorOpenRefetchDecision {
  // A snapshot read lets the bundled adapter recheck Goose configuration on its host.
  if (
    input.supportsBundledGoose &&
    (!input.fixedProvider || input.selectedProvider === "goose") &&
    input.entries?.some((entry) => entry.provider === "goose" && entry.enabled)
  ) {
    return "refetch-always";
  }
  if (!input.selectedProvider) {
    return "refetch-stale";
  }
  const selectedEntry = input.entries?.find((entry) => entry.provider === input.selectedProvider);
  if (!selectedEntry || selectedEntry.status === "loading") {
    return "refetch-always";
  }
  return "refetch-stale";
}

interface UseProvidersSnapshotResult {
  entries: ProviderSnapshotEntry[] | undefined;
  isLoading: boolean;
  isFetching: boolean;
  isRefreshing: boolean;
  error: string | null;
  supportsSnapshot: boolean;
  refresh: (providers?: AgentProvider[]) => Promise<void>;
  refetchIfStale: (
    selectedProvider?: AgentProvider | null,
    options?: { fixedProvider?: boolean },
  ) => void;
}

interface UseProvidersSnapshotOptions {
  activeAgentProvider?: AgentProvider;
  enabled?: boolean;
  cwd?: string | null;
}

export function useProvidersSnapshot(
  serverId: string | null,
  options: UseProvidersSnapshotOptions = {},
): UseProvidersSnapshotResult {
  const retainedPanelActive = useRetainedPanelActive();
  const queryClient = useQueryClient();
  const client = useHostRuntimeClient(serverId ?? "");
  const enabled = (options.enabled ?? true) && retainedPanelActive;
  const cwd = normalizeProvidersSnapshotCwd(options.cwd);
  const supportsSnapshot = useSessionStore(
    (state) => state.sessions[serverId ?? ""]?.serverInfo?.features?.providersSnapshot === true,
  );
  const supportsBundledGoose = useSessionStore(
    (state) => state.sessions[serverId ?? ""]?.serverInfo?.features?.gooseProvider === true,
  );

  const queryKey = useMemo(() => providersSnapshotQueryKey(serverId, cwd), [cwd, serverId]);

  const snapshotQuery = useHostQuery({
    serverId,
    queryKey,
    // The content-hash cache already owns catalog and model identity.
    structuralSharing: false,
    dataShape: "value",
    staleTimeMs: "untilInvalidated",
    gcTime: Infinity,
    enabled: Boolean(enabled && supportsSnapshot && serverId),
    read: (hostClient, { signal }) =>
      fetchProvidersSnapshot({
        client: hostClient,
        serverId: serverId ?? "",
        cwd,
        queryClient,
        signal,
      }),
  });

  const refreshMutation = useMutation({
    mutationFn: async (providers?: AgentProvider[]) => {
      if (!client || !serverId) {
        return;
      }
      await refreshAndApplyProvidersSnapshot({
        client,
        queryClient,
        serverId,
        cwd,
        providers,
      });
    },
  });
  const {
    mutate: requestCatalogs,
    mutateAsync: refreshSnapshot,
    isPending: isRefreshing,
  } = refreshMutation;

  const refresh = useCallback(
    async (providers?: AgentProvider[]) => {
      await refreshSnapshot(providers);
    },
    [refreshSnapshot],
  );

  // A restored chat needs its own model controls before the picker opens.
  // A later daemon restart can drop a previously loaded catalog.
  const attempted = useRef<{ client: typeof client; key: string } | null>(null);
  const provider = agentCatalogToRefresh(snapshotQuery.data?.entries, options.activeAgentProvider);
  useEffect(() => {
    if (!provider) {
      attempted.current = null;
      return;
    }
    if (!enabled || !client || !cwd || !serverId || isRefreshing || !supportsSnapshot) return;
    const key = JSON.stringify([serverId, cwd, provider]);
    if (attempted.current?.client === client && attempted.current.key === key) return;
    attempted.current = { client, key };
    requestCatalogs([provider]);
  }, [enabled, client, cwd, provider, serverId, isRefreshing, supportsSnapshot, requestCatalogs]);

  const refetchIfStale = useCallback(
    (selectedProvider?: AgentProvider | null, refetchOptions?: { fixedProvider?: boolean }) => {
      const missing = missingSelectorCatalogs(
        snapshotQuery.data?.entries,
        refetchOptions?.fixedProvider ? selectedProvider : null,
      );
      if (missing.length > 0) {
        if (!isRefreshing) requestCatalogs(missing);
        return;
      }
      const decision = selectorOpenRefetchDecision({
        entries: snapshotQuery.data?.entries,
        selectedProvider,
        supportsBundledGoose,
        fixedProvider: refetchOptions?.fixedProvider,
      });
      if (decision === "refetch-always") {
        void queryClient.refetchQueries({ queryKey, type: "active" });
        return;
      }
      void queryClient.refetchQueries({ queryKey, type: "active", stale: true });
    },
    [
      queryClient,
      queryKey,
      snapshotQuery.data?.entries,
      supportsBundledGoose,
      isRefreshing,
      requestCatalogs,
    ],
  );

  return {
    entries: snapshotQuery.data?.entries ?? undefined,
    isLoading: snapshotQuery.isLoading,
    isFetching: snapshotQuery.isFetching,
    isRefreshing,
    error: snapshotQuery.error instanceof Error ? snapshotQuery.error.message : null,
    supportsSnapshot,
    refresh,
    refetchIfStale,
  };
}

export function prefetchProvidersSnapshot(
  serverId: string,
  client: DaemonClient,
  options: { cwd?: string | null } = {},
): void {
  const cwd = normalizeProvidersSnapshotCwd(options.cwd);
  const queryKey = providersSnapshotQueryKey(serverId, cwd);
  void singletonQueryClient.prefetchQuery({
    queryKey,
    staleTime: Infinity,
    structuralSharing: false,
    queryFn: ({ signal }) =>
      fetchProvidersSnapshot({ client, serverId, cwd, queryClient: singletonQueryClient, signal }),
  });
}
