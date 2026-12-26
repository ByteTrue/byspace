import { useState, useCallback, useEffect, useMemo } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { ComboboxOption } from "@/widgets/combobox";
import type { ToastApi } from "@/widgets/toast-host";
import {
  checkoutBranchSuggestionsQueryKey,
  invalidateCheckoutGitQueriesForConnection,
} from "@/git/query-keys";
import {
  createBranchSwitcherOperations,
  type BranchSwitcherConnection,
} from "@/git/branch-switcher-operations";
import { confirmDialog } from "@/utils/confirm-dialog";

interface BranchSuggestionOption {
  name: string;
  hasLocal?: boolean;
  hasRemote?: boolean;
}

type BranchSuggestionsPayload = Awaited<
  ReturnType<BranchSwitcherConnection["getBranchSuggestions"]>
>;

interface BranchSuggestionsSnapshot {
  serverId: string;
  cwd: string;
  connectionEpoch: number;
  payload: BranchSuggestionsPayload;
}

class BranchSuggestionsRequestError extends Error {
  constructor(
    message: string,
    readonly serverId: string,
    readonly cwd: string,
    readonly connectionEpoch: number,
  ) {
    super(message);
    this.name = "BranchSuggestionsRequestError";
  }
}

export type BranchSuggestionScope = "local" | "remote" | "local-and-remote";

export interface BranchSwitcherOption extends ComboboxOption {
  scope?: BranchSuggestionScope;
}

interface BranchSuggestionLabels {
  local: string;
  remote: string;
}

export function resolveBranchSuggestionScope(
  branch: BranchSuggestionOption,
): BranchSuggestionScope | undefined {
  if (branch.hasLocal && branch.hasRemote) return "local-and-remote";
  if (branch.hasLocal) return "local";
  if (branch.hasRemote) return "remote";
  return undefined;
}

export function describeBranchSuggestion(
  branch: BranchSuggestionOption,
  labels: BranchSuggestionLabels,
): string | undefined {
  const parts: string[] = [];
  if (branch.hasLocal) parts.push(labels.local);
  if (branch.hasRemote) parts.push(labels.remote);
  return parts.length > 0 ? parts.join(" • ") : undefined;
}

export function buildBranchSwitcherOptions(input: {
  branchDetails?: ReadonlyArray<BranchSuggestionOption>;
  branches?: readonly string[];
  occupiedBranches?: readonly string[];
  currentBranchName: string | null;
  labels: BranchSuggestionLabels;
}): BranchSwitcherOption[] {
  const occupied = new Set(input.occupiedBranches ?? []);
  const isAvailable = (name: string) => name === input.currentBranchName || !occupied.has(name);

  if (input.branchDetails && input.branchDetails.length > 0) {
    return input.branchDetails
      .filter((branch) => isAvailable(branch.name))
      .map((branch) => ({
        id: branch.name,
        label: branch.name,
        description: describeBranchSuggestion(branch, input.labels),
        scope: resolveBranchSuggestionScope(branch),
      }));
  }
  const branches = input.branches ?? [];
  return branches.filter(isAvailable).map((name) => ({ id: name, label: name }));
}

interface UseBranchSwitcherInput {
  connection: BranchSwitcherConnection | null;
  normalizedServerId: string;
  workspaceDirectory: string | null;
  currentBranchName: string | null;
  isGitCheckout: boolean;
  isConnected: boolean;
  connectionEpoch: number;
  toast: ToastApi;
  queryClient: QueryClient;
}

interface UseBranchSwitcherResult {
  branchOptions: BranchSwitcherOption[];
  isOpen: boolean;
  setIsOpen: (open: boolean) => void;
  handleBranchSelect: (branchId: string) => void;
  invalidateStashAndCheckout: () => Promise<void>;
}

export function useBranchSwitcher({
  connection,
  normalizedServerId,
  workspaceDirectory,
  currentBranchName,
  isGitCheckout,
  isConnected,
  connectionEpoch,
  toast,
  queryClient,
}: UseBranchSwitcherInput): UseBranchSwitcherResult {
  const { t } = useTranslation();
  const [isOpen, setIsOpen] = useState(false);

  // Git operations and their directory-backed caches are bound to the server and
  // workspace directory; the opaque workspace id never participates.
  const operations = useMemo(
    () =>
      connection && workspaceDirectory
        ? createBranchSwitcherOperations(connection, workspaceDirectory)
        : null,
    [connection, workspaceDirectory],
  );

  const branchSuggestionsQueryKey = useMemo(
    () => checkoutBranchSuggestionsQueryKey(normalizedServerId, workspaceDirectory ?? ""),
    [normalizedServerId, workspaceDirectory],
  );
  const branchSuggestionsQueryEnabled =
    isOpen && isGitCheckout && Boolean(operations) && isConnected;
  const branchSuggestionsQuery = useQuery({
    queryKey: branchSuggestionsQueryKey,
    queryFn: async (): Promise<BranchSuggestionsSnapshot> => {
      const requestServerId = normalizedServerId;
      const requestCwd = workspaceDirectory ?? "";
      const requestEpoch = connectionEpoch;
      if (!operations || !workspaceDirectory) {
        throw new BranchSuggestionsRequestError(
          t("common.errors.daemonConnectionUnavailable"),
          requestServerId,
          requestCwd,
          requestEpoch,
        );
      }
      try {
        const payload = await operations.getBranchSuggestions(200);
        if (payload.error) {
          throw new Error(payload.error);
        }
        return {
          serverId: requestServerId,
          cwd: requestCwd,
          connectionEpoch: requestEpoch,
          payload,
        };
      } catch (error) {
        throw new BranchSuggestionsRequestError(
          error instanceof Error ? error.message : String(error),
          requestServerId,
          requestCwd,
          requestEpoch,
        );
      }
    },
    enabled: branchSuggestionsQueryEnabled,
    retry: false,
    staleTime: 15_000,
  });
  const dataMatchesCurrentIdentity =
    branchSuggestionsQuery.data !== undefined &&
    branchSuggestionsQuery.data.serverId === normalizedServerId &&
    branchSuggestionsQuery.data.cwd === workspaceDirectory &&
    branchSuggestionsQuery.data.connectionEpoch === connectionEpoch;
  const errorMatchesCurrentIdentity =
    branchSuggestionsQuery.error instanceof BranchSuggestionsRequestError &&
    branchSuggestionsQuery.error.serverId === normalizedServerId &&
    branchSuggestionsQuery.error.cwd === (workspaceDirectory ?? "") &&
    branchSuggestionsQuery.error.connectionEpoch === connectionEpoch;
  const branchSuggestions = dataMatchesCurrentIdentity
    ? branchSuggestionsQuery.data?.payload
    : undefined;

  // Switching connection identity must not leave a same-key request in flight:
  // TanStack dedupes a new fetch onto an unfinished fetch when there is no data.
  // Cancel the old request on identity change so the effect below can start the
  // current identity's request immediately.
  useEffect(() => {
    return () => {
      const query = queryClient
        .getQueryCache()
        .find({ queryKey: branchSuggestionsQueryKey, exact: true });
      if (query && query.getObserversCount() <= 1) {
        void queryClient.cancelQueries({ queryKey: branchSuggestionsQueryKey, exact: true });
      }
    };
  }, [branchSuggestionsQueryKey, connectionEpoch, queryClient]);

  // Let TanStack own invalidation and refetching. Current-identity failures are
  // terminal until the user reopens the switcher or the query is invalidated;
  // only stale-identity data/errors trigger an automatic refresh.
  useEffect(() => {
    if (!branchSuggestionsQueryEnabled || dataMatchesCurrentIdentity) return;
    if (errorMatchesCurrentIdentity) return;
    const queryState = queryClient.getQueryState(branchSuggestionsQueryKey);
    if (queryState?.fetchStatus === "fetching" || queryState?.fetchStatus === "paused") {
      return;
    }
    void queryClient.invalidateQueries({ queryKey: branchSuggestionsQueryKey, exact: true });
  }, [
    branchSuggestionsQuery.data,
    branchSuggestionsQuery.error,
    branchSuggestionsQueryEnabled,
    branchSuggestionsQueryKey,
    connectionEpoch,
    dataMatchesCurrentIdentity,
    errorMatchesCurrentIdentity,
    queryClient,
  ]);

  const branchOptions = useMemo<BranchSwitcherOption[]>(() => {
    const labels: BranchSuggestionLabels = {
      local: t("branchSwitcher.localBranch"),
      remote: t("branchSwitcher.remoteBranch"),
    };
    return buildBranchSwitcherOptions({
      branchDetails: branchSuggestions?.branchDetails,
      branches: branchSuggestions?.branches,
      occupiedBranches: branchSuggestions?.occupiedBranches,
      currentBranchName,
      labels,
    });
  }, [branchSuggestions, currentBranchName, t]);

  const invalidateStashAndCheckout = useCallback(async () => {
    if (!workspaceDirectory) return;
    await invalidateCheckoutGitQueriesForConnection(queryClient, {
      serverId: normalizedServerId,
      cwd: workspaceDirectory,
    });
  }, [queryClient, normalizedServerId, workspaceDirectory]);

  const maybeRestoreStashForBranch = useCallback(
    async (branchId: string) => {
      if (!operations) return;
      try {
        const stashPayload = await operations.listBySpaceStashes();
        const targetStash = stashPayload.entries.find((e) => e.branch === branchId);
        if (!targetStash) return;
        const shouldRestore = await confirmDialog({
          title: t("branchSwitcher.restoreStashTitle"),
          message: t("branchSwitcher.restoreStashMessage"),
          confirmLabel: t("branchSwitcher.restore"),
          cancelLabel: t("branchSwitcher.later"),
        });
        if (!shouldRestore) return;
        const popPayload = await operations.popStash(targetStash.index);
        if (popPayload.error) {
          toast.error(popPayload.error.message);
        } else {
          toast.show(t("branchSwitcher.stashRestored"));
        }
        await invalidateStashAndCheckout();
      } catch {
        // Non-critical — user can still restore on next branch switch
      }
    },
    [operations, invalidateStashAndCheckout, toast, t],
  );

  const stashAndSwitch = useCallback(
    async (branchId: string) => {
      if (!operations) return;
      const shouldStash = await confirmDialog({
        title: t("branchSwitcher.uncommittedTitle"),
        message: t("branchSwitcher.uncommittedMessage"),
        confirmLabel: t("branchSwitcher.stashAndSwitch"),
        cancelLabel: t("common.actions.cancel"),
      });
      if (!shouldStash) return;

      try {
        const stashPayload = await operations.saveStash(currentBranchName ?? undefined);
        if (stashPayload.error) {
          toast.error(stashPayload.error.message);
          return;
        }
        await invalidateStashAndCheckout();
        const switchPayload = await operations.switchBranch(branchId);
        if (switchPayload.error) {
          toast.error(switchPayload.error.message);
          return;
        }
        await invalidateStashAndCheckout();
      } catch (err) {
        toast.error(err instanceof Error ? err.message : t("branchSwitcher.failedToStash"));
      }
    },
    [operations, currentBranchName, invalidateStashAndCheckout, toast, t],
  );

  const handleBranchSelect = useCallback(
    (branchId: string) => {
      if (branchId === currentBranchName) return;

      void (async () => {
        if (!operations) return;
        try {
          const payload = await operations.switchBranch(branchId);
          if (payload.error) {
            // If the error is about uncommitted changes, offer the stash dialog
            if (payload.error.message.toLowerCase().includes("uncommitted")) {
              await stashAndSwitch(branchId);
              return;
            }
            toast.error(payload.error.message);
            return;
          }
          // Success — refresh the checkout state and check for stashes on the target branch
          await invalidateStashAndCheckout();
          await maybeRestoreStashForBranch(branchId);
        } catch (err) {
          toast.error(err instanceof Error ? err.message : t("branchSwitcher.failedToSwitch"));
        }
      })();
    },
    [
      operations,
      currentBranchName,
      invalidateStashAndCheckout,
      maybeRestoreStashForBranch,
      stashAndSwitch,
      t,
      toast,
    ],
  );

  return { branchOptions, isOpen, setIsOpen, handleBranchSelect, invalidateStashAndCheckout };
}
