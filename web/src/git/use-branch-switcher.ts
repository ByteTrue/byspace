import { useState, useCallback, useEffect, useMemo, useLayoutEffect, useRef } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { ComboboxOption } from "@/widgets/combobox";
import type { ToastApi } from "@/widgets/toast-host";
import {
  inspectQueryConnectionScope,
  refreshQueryAfterConnectionScopeChange,
  trackQueryConnectionScope,
  type QueryConnectionScope,
} from "@/data/query-connection-scope";
import {
  branchSuggestionsForServer,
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

function abortedBranchSuggestionsError(): Error {
  const error = new Error("Branch suggestions request aborted");
  error.name = "AbortError";
  return error;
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
  const connectionScope = useMemo<QueryConnectionScope>(
    () => ({
      serverId: normalizedServerId,
      connection,
      epoch: connectionEpoch,
      connected: isConnected,
    }),
    [normalizedServerId, connection, connectionEpoch, isConnected],
  );
  // A confirmation can outlive the checkout or connection that opened it.
  const checkoutVersion = useRef(0);
  useLayoutEffect(
    () => () => {
      checkoutVersion.current++;
    },
    [operations, connectionScope, currentBranchName],
  );
  // A successful switch changes the branch name while the restore check is pending.
  // Invalidate the check if the user starts another switch or leaves this checkout.
  const restoreVersion = useRef(0);
  useLayoutEffect(
    () => () => {
      restoreVersion.current++;
    },
    [operations, connectionScope],
  );
  const cachedQuery = queryClient.getQueryCache().find({
    queryKey: branchSuggestionsQueryKey,
    exact: true,
  });
  const scopeStatus = inspectQueryConnectionScope(cachedQuery, connectionScope);
  const connectionScopeChanged = scopeStatus.scopeChanged;
  const requestEnabled = isOpen && isGitCheckout && Boolean(operations) && isConnected;

  const branchSuggestionsQueryFn = useMemo(
    () =>
      trackQueryConnectionScope(
        connectionScope,
        async ({ signal }): Promise<BranchSuggestionsPayload> => {
          if (signal.aborted) throw abortedBranchSuggestionsError();
          if (!operations) {
            throw new Error(t("common.errors.daemonConnectionUnavailable"));
          }
          const payload = await operations.getBranchSuggestions(200);
          if (signal.aborted) throw abortedBranchSuggestionsError();
          if (payload.error) {
            throw new Error(payload.error);
          }
          return payload;
        },
      ),
    [connectionScope, operations, t],
  );
  const branchSuggestionsQuery = useQuery<BranchSuggestionsPayload>({
    queryKey: branchSuggestionsQueryKey,
    queryFn: branchSuggestionsQueryFn,
    enabled: requestEnabled,
    retry: false,
    staleTime: 15_000,
  });

  // Stale-scope results are hidden during the render that detects them. Once
  // React Query has applied the new connection options, cancel this directory's
  // replaced request and refresh active views once; other directories of the
  // same host stay stale until they are opened.
  useEffect(() => {
    if (!connectionScopeChanged) return;
    return refreshQueryAfterConnectionScopeChange({
      queryClient,
      queryKey: branchSuggestionsQueryKey,
      connectionScope,
      requestEnabled,
      invalidateQueryKey: branchSuggestionsForServer(normalizedServerId),
      invalidateExact: false,
      queryFn: branchSuggestionsQueryFn,
    });
  }, [
    branchSuggestionsQueryFn,
    branchSuggestionsQueryKey,
    connectionScope,
    connectionScopeChanged,
    normalizedServerId,
    queryClient,
    requestEnabled,
  ]);

  const canShowBranchSuggestions =
    !scopeStatus.refreshPending &&
    !branchSuggestionsQuery.isFetching &&
    !branchSuggestionsQuery.isError;
  const branchSuggestions = canShowBranchSuggestions ? branchSuggestionsQuery.data : undefined;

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
    async (branchId: string, version: number) => {
      if (!operations) return;
      let retried = false;
      while (version === restoreVersion.current) {
        const stashes = await operations.listBySpaceStashes().catch(() => null);
        if (version !== restoreVersion.current) return;
        if (!stashes || stashes.error) {
          const retry = await confirmDialog({
            title: t("branchSwitcher.stashListFailed"),
            message: t("branchSwitcher.stashListRetry"),
            confirmLabel: t("common.actions.retry"),
            cancelLabel: t("common.actions.dismiss"),
          });
          if (!retry) return;
          retried = true;
          continue;
        }
        if (retried) {
          await invalidateStashAndCheckout();
          if (version !== restoreVersion.current) return;
        }

        const targetStash = stashes.entries.find((entry) => entry.branch === branchId);
        if (!targetStash) return;
        const shouldRestore = await confirmDialog({
          title: t("branchSwitcher.restoreStashTitle"),
          message: t("branchSwitcher.restoreStashMessage"),
          confirmLabel: t("branchSwitcher.restore"),
          cancelLabel: t("branchSwitcher.later"),
        });
        if (!shouldRestore || version !== restoreVersion.current) return;

        const result = await operations.popStash(targetStash.index).catch(() => null);
        if (version === restoreVersion.current) {
          if (result?.error?.code === "MERGE_CONFLICT") {
            toast.show(t("branchSwitcher.stashPopConflict"), {
              variant: "error",
              durationMs: null,
            });
          } else if (!result) {
            toast.error(t("branchSwitcher.failedToRestoreStash"));
          } else if (result.error) {
            toast.error(result.error.message);
          } else {
            toast.show(t("branchSwitcher.stashRestored"));
          }
        }
        await invalidateStashAndCheckout();
        return;
      }
    },
    [operations, invalidateStashAndCheckout, toast, t],
  );

  const stashAndSwitch = useCallback(
    async (branchId: string) => {
      if (!operations) return;
      const version = checkoutVersion.current;
      const shouldStash = await confirmDialog({
        title: t("branchSwitcher.uncommittedTitle"),
        message: t("branchSwitcher.uncommittedMessage"),
        confirmLabel: t("branchSwitcher.stashAndSwitch"),
        cancelLabel: t("common.actions.cancel"),
      });
      if (!shouldStash || version !== checkoutVersion.current) return;

      let saved = false;
      try {
        const stashPayload = await operations.saveStash(currentBranchName ?? undefined);
        if (stashPayload.error) {
          toast.error(stashPayload.error.message);
          return;
        }
        saved = true;
        await invalidateStashAndCheckout();
        if (version !== checkoutVersion.current) return;
        const switchPayload = await operations.switchBranch(branchId);
        if (switchPayload.error) {
          toast.error(t("branchSwitcher.stashKept", { error: switchPayload.error.message }));
          return;
        }
        await invalidateStashAndCheckout();
      } catch (err) {
        const error =
          err instanceof Error
            ? err.message
            : t(saved ? "branchSwitcher.failedToSwitch" : "branchSwitcher.failedToStash");
        toast.error(saved ? t("branchSwitcher.stashKept", { error }) : error);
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
          const version = checkoutVersion.current;
          const restoreAttempt = ++restoreVersion.current;
          const payload = await operations.switchBranch(branchId);
          if (payload.error) {
            // If the error is about uncommitted changes, offer the stash dialog
            if (version !== checkoutVersion.current) return;
            if (payload.dirty) {
              await stashAndSwitch(branchId);
              return;
            }
            toast.error(payload.error.message);
            return;
          }
          // Success — refresh the checkout state and check for stashes on the target branch
          await invalidateStashAndCheckout();
          await maybeRestoreStashForBranch(branchId, restoreAttempt);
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
