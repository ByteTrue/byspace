import { useState, useCallback, useEffect, useMemo } from "react";
import { useQuery, type Query, type QueryClient } from "@tanstack/react-query";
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

type BranchSwitcherOperations = ReturnType<typeof createBranchSwitcherOperations>;

// The query cache is keyed only by (serverId, cwd); requestScope separates the
// connection that produced a payload from a newer one without encoding that
// identity into cached data or errors. A transport reconnect keeps the same
// DaemonConnection object, so connectionEpoch is a reconnect notification: the
// host runtime can invalidate before the replacement connection renders, and a
// returning host can still have a fresh payload cached under the previous epoch.
interface BranchSuggestionsRequestScope {
  serverId: string;
  cwd: string;
  connectionEpoch: number;
  connection: BranchSwitcherConnection | null;
  operations: BranchSwitcherOperations | null;
}

interface BranchSuggestionsRequestAttempt {
  scope: BranchSuggestionsRequestScope;
  cancel: () => void;
}

interface BranchSuggestionsRequestState {
  latestScope: BranchSuggestionsRequestScope | null;
  latestEnabled: boolean;
  activeAttempt: BranchSuggestionsRequestAttempt | null;
  settledScope: BranchSuggestionsRequestScope | null;
}

const requestStates = new WeakMap<Query, BranchSuggestionsRequestState>();

function getRequestState(query: Query): BranchSuggestionsRequestState {
  let state = requestStates.get(query);
  if (!state) {
    state = {
      latestScope: null,
      latestEnabled: false,
      activeAttempt: null,
      settledScope: null,
    };
    requestStates.set(query, state);
  }
  return state;
}

function isSameRequestScope(
  left: BranchSuggestionsRequestScope | null | undefined,
  right: BranchSuggestionsRequestScope,
): boolean {
  return (
    left != null &&
    left.serverId === right.serverId &&
    left.cwd === right.cwd &&
    left.connectionEpoch === right.connectionEpoch &&
    left.connection === right.connection
  );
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

function createRequestCancelSignal(): { promise: Promise<"cancelled">; cancel: () => void } {
  let cancel!: () => void;
  const promise = new Promise<"cancelled">((resolve) => {
    cancel = () => resolve("cancelled");
  });
  return { promise, cancel };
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
  const requestScope = useMemo<BranchSuggestionsRequestScope>(
    () => ({
      serverId: normalizedServerId,
      cwd: workspaceDirectory ?? "",
      connectionEpoch,
      connection,
      operations,
    }),
    [connection, connectionEpoch, normalizedServerId, operations, workspaceDirectory],
  );

  const branchSuggestionsQueryKey = useMemo(
    () => checkoutBranchSuggestionsQueryKey(normalizedServerId, workspaceDirectory ?? ""),
    [normalizedServerId, workspaceDirectory],
  );
  const branchSuggestionsQueryEnabled =
    isOpen && isGitCheckout && Boolean(operations) && isConnected;

  const branchSuggestionsQuery = useQuery<BranchSuggestionsPayload>({
    queryKey: branchSuggestionsQueryKey,
    queryFn: async ({ client, queryKey, signal }): Promise<BranchSuggestionsPayload> => {
      const query = client.getQueryCache().find({ queryKey, exact: true });
      if (!query) {
        throw new Error(t("common.errors.daemonConnectionUnavailable"));
      }
      const state = getRequestState(query);
      state.latestScope = requestScope;
      let scope = requestScope;
      let currentAttempt: BranchSuggestionsRequestAttempt | null = null;
      let removeAbortListener: () => void = () => undefined;
      const aborted = new Promise<"aborted">((resolve) => {
        if (signal.aborted) {
          resolve("aborted");
          return;
        }
        const onAbort = () => resolve("aborted");
        signal.addEventListener("abort", onAbort, { once: true });
        removeAbortListener = () => signal.removeEventListener("abort", onAbort);
      });

      try {
        while (true) {
          if (signal.aborted) {
            throw new Error("Branch suggestions request aborted");
          }
          if (!scope.operations) {
            state.settledScope = scope;
            throw new Error(t("common.errors.daemonConnectionUnavailable"));
          }
          const cancelSignal = createRequestCancelSignal();
          currentAttempt = { scope, cancel: cancelSignal.cancel };
          state.activeAttempt = currentAttempt;

          let request: Promise<BranchSuggestionsPayload>;
          try {
            request = scope.operations.getBranchSuggestions(200);
          } catch (error) {
            request = Promise.reject(error);
          }

          const outcome = await Promise.race([
            request.then(
              (payload) => ({ kind: "payload" as const, payload }),
              (error: unknown) => ({ kind: "error" as const, error }),
            ),
            cancelSignal.promise.then(() => ({ kind: "cancelled" as const })),
            aborted.then(() => ({ kind: "aborted" as const })),
          ]);

          if (state.activeAttempt === currentAttempt) {
            state.activeAttempt = null;
          }
          currentAttempt = null;

          if (outcome.kind === "aborted") {
            throw new Error("Branch suggestions request aborted");
          }

          const latestScope = state.latestScope;
          const scopeChanged = latestScope !== null && !isSameRequestScope(scope, latestScope);
          if (outcome.kind === "cancelled" || (scopeChanged && state.latestEnabled)) {
            if (latestScope && state.latestEnabled) {
              scope = latestScope;
              continue;
            }
            if (outcome.kind === "cancelled") {
              state.settledScope = scope;
              throw new Error("Branch suggestions request superseded");
            }
          }

          if (outcome.kind === "error") {
            state.settledScope = scope;
            throw outcome.error instanceof Error ? outcome.error : new Error(String(outcome.error));
          }

          const payload = outcome.payload;
          if (payload.error) {
            state.settledScope = scope;
            throw new Error(payload.error);
          }

          state.settledScope = scope;
          return payload;
        }
      } finally {
        removeAbortListener();
        if (currentAttempt && state.activeAttempt === currentAttempt) {
          state.activeAttempt = null;
        }
      }
    },
    enabled: branchSuggestionsQueryEnabled,
    retry: false,
    staleTime: 15_000,
  });

  // Connection/scope changes are handled at the request boundary: update the
  // latest scope, cancel a stale active attempt so its query function restarts
  // with the new connection, and refresh a settled payload/error from an older
  // scope when no attempt is active. Observers share one request state per query.
  useEffect(() => {
    const query = queryClient
      .getQueryCache()
      .find({ queryKey: branchSuggestionsQueryKey, exact: true });
    if (!query) return;
    const state = getRequestState(query);
    state.latestScope = requestScope;
    state.latestEnabled = branchSuggestionsQueryEnabled;
    if (
      branchSuggestionsQueryEnabled &&
      state.activeAttempt &&
      !isSameRequestScope(state.activeAttempt.scope, requestScope)
    ) {
      state.activeAttempt.cancel();
    }
    if (!branchSuggestionsQueryEnabled) return;
    if (state.activeAttempt) return;
    const hasSettledResult = query.state.data !== undefined || query.state.error !== null;
    if (!hasSettledResult) return;
    if (isSameRequestScope(state.settledScope, requestScope)) return;
    void queryClient.invalidateQueries({ queryKey: branchSuggestionsQueryKey, exact: true });
  }, [branchSuggestionsQueryEnabled, branchSuggestionsQueryKey, queryClient, requestScope]);

  const requestQuery = queryClient
    .getQueryCache()
    .find({ queryKey: branchSuggestionsQueryKey, exact: true });
  const requestState = requestQuery ? requestStates.get(requestQuery) : undefined;
  const settledScope = requestState ? requestState.settledScope : undefined;
  const branchSuggestions =
    settledScope && isSameRequestScope(settledScope, requestScope)
      ? branchSuggestionsQuery.data
      : undefined;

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
