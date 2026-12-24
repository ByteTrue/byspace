import { useState, useCallback, useEffect, useMemo } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { ComboboxOption } from "@/widgets/combobox";
import type { ToastApi } from "@/widgets/toast-host";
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

// The cache key is only (serverId, cwd). connectionEpoch is a reconnect
// notification that refreshes the directory's query; it never enters the key,
// payload, or error.
interface BranchSwitcherConnectionScope {
  connection: BranchSwitcherConnection | null;
  epoch: number;
  connected: boolean;
}

function sameConnectionScope(
  left: BranchSwitcherConnectionScope,
  right: BranchSwitcherConnectionScope,
): boolean {
  return (
    left.connection === right.connection &&
    left.epoch === right.epoch &&
    left.connected === right.connected
  );
}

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
  const connectionScope = useMemo<BranchSwitcherConnectionScope>(
    () => ({ connection, epoch: connectionEpoch, connected: isConnected }),
    [connection, connectionEpoch, isConnected],
  );
  const [appliedConnectionScopes, setAppliedConnectionScopes] = useState<
    ReadonlyMap<string, BranchSwitcherConnectionScope>
  >(() => new Map([[normalizedServerId, connectionScope]]));
  const appliedConnectionScope = appliedConnectionScopes.get(normalizedServerId);
  const connectionNeedsRefresh =
    appliedConnectionScope !== undefined &&
    !sameConnectionScope(appliedConnectionScope, connectionScope);

  const branchSuggestionsQueryEnabled =
    isOpen && isGitCheckout && Boolean(operations) && isConnected && !connectionNeedsRefresh;

  const branchSuggestionsQuery = useQuery<BranchSuggestionsPayload>({
    queryKey: branchSuggestionsQueryKey,
    queryFn: async ({ signal }): Promise<BranchSuggestionsPayload> => {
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
    enabled: branchSuggestionsQueryEnabled,
    retry: false,
    staleTime: 15_000,
  });

  // A connection replacement or reconnect advances this observer's applied
  // scope. Cancel this directory's old request and mark all directories of
  // the same host stale: an inactive directory may still have a fresh cache
  // from the replaced connection when we return. Only enabled views refetch.
  useEffect(() => {
    const appliedScope = appliedConnectionScopes.get(normalizedServerId);
    if (appliedScope === undefined) {
      setAppliedConnectionScopes((previous) =>
        new Map(previous).set(normalizedServerId, connectionScope),
      );
      return;
    }
    if (sameConnectionScope(appliedScope, connectionScope)) return;
    void queryClient.cancelQueries({ queryKey: branchSuggestionsQueryKey, exact: true });
    void queryClient.invalidateQueries({
      queryKey: branchSuggestionsForServer(normalizedServerId),
      refetchType: "none",
    });
    setAppliedConnectionScopes((previous) =>
      new Map(previous).set(normalizedServerId, connectionScope),
    );
  }, [
    appliedConnectionScopes,
    branchSuggestionsQueryKey,
    connectionScope,
    normalizedServerId,
    queryClient,
  ]);

  const canShowBranchSuggestions =
    !connectionNeedsRefresh &&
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
