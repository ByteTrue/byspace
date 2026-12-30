import type { QueryClient } from "@tanstack/react-query";
import type { CheckoutStatusResponse, CheckoutStatusUpdate } from "@/protocol/messages";
import equal from "fast-deep-equal/es6";
import {
  checkoutCommitsQueryKey,
  checkoutPrStatusQueryKey,
  checkoutStatusQueryKey,
  invalidatePrPaneTimelineForCheckout,
} from "@/git/query-keys";
import { type CheckoutPrStatusPayload, normalizeCheckoutPrStatusPayload } from "@/git/pr-status";

export type CheckoutStatusPayload = CheckoutStatusResponse["payload"] & {
  comparisonBaseRevision?: number;
};
export type { CheckoutPrStatusPayload } from "@/git/pr-status";

import type { WorkspaceGitClient } from "@/daemon/daemon-connection";

export type CheckoutStatusConnection = Pick<WorkspaceGitClient, "getCheckoutStatus">;

function withComparisonBaseRevision(
  payload: CheckoutStatusPayload,
  previous?: CheckoutStatusPayload,
): CheckoutStatusPayload {
  // Returning to a previously selected ref must not reopen its old diff or
  // accept a late frame from that subscription.
  const revision =
    (previous?.comparisonBaseRevision ?? 0) +
    (previous && previous.baseRef !== payload.baseRef ? 1 : 0);
  return revision ? { ...payload, comparisonBaseRevision: revision } : payload;
}

export async function fetchCheckoutStatus({
  queryClient,
  connection,
  serverId,
  cwd,
}: {
  queryClient?: QueryClient;
  connection: CheckoutStatusConnection;
  serverId: string;
  cwd: string;
}): Promise<CheckoutStatusPayload> {
  const payload = await connection.getCheckoutStatus(cwd);
  return withComparisonBaseRevision(
    payload,
    queryClient?.getQueryData<CheckoutStatusPayload>(checkoutStatusQueryKey(serverId, cwd)),
  );
}

export async function ensureCheckoutStatus({
  queryClient,
  connection,
  serverId,
  cwd,
}: {
  queryClient: QueryClient;
  connection: CheckoutStatusConnection;
  serverId: string;
  cwd: string;
}): Promise<CheckoutStatusPayload> {
  return await queryClient.fetchQuery({
    queryKey: checkoutStatusQueryKey(serverId, cwd),
    queryFn: () => fetchCheckoutStatus({ queryClient, connection, serverId, cwd }),
    staleTime: Infinity,
  });
}

export function applyCheckoutStatusUpdateFromEvent({
  queryClient,
  serverId,
  message,
}: {
  queryClient: QueryClient;
  serverId: string;
  message: CheckoutStatusUpdate;
}): void {
  const { payload } = message;
  const prStatus = payload.prStatus
    ? normalizeCheckoutPrStatusPayload(payload.prStatus)
    : undefined;
  const cachePayload = prStatus ? { ...payload, prStatus } : payload;
  const statusKey = checkoutStatusQueryKey(serverId, payload.cwd);
  const previous = queryClient.getQueryData<CheckoutStatusPayload>(statusKey);
  if (previous && previous.baseRef !== payload.baseRef) {
    void queryClient.cancelQueries({ queryKey: statusKey, exact: true });
    queryClient.removeQueries({
      queryKey: ["checkoutDiff", serverId, payload.cwd],
      type: "inactive",
      predicate: (query) => query.queryKey[3] !== "uncommitted",
    });
  }
  queryClient.setQueryData(statusKey, withComparisonBaseRevision(cachePayload, previous));
  void queryClient.invalidateQueries({
    queryKey: checkoutCommitsQueryKey(serverId, payload.cwd),
  });
  if (!prStatus) {
    return;
  }

  const previousPrStatus = queryClient.getQueryData<CheckoutPrStatusPayload>(
    checkoutPrStatusQueryKey(serverId, prStatus.cwd),
  );
  queryClient.setQueryData(checkoutPrStatusQueryKey(serverId, prStatus.cwd), prStatus);

  // The PR activity timeline has no push channel; mark it stale when the pushed PR status
  // meaningfully changed. Active panes refetch immediately, evicted ones on next mount.
  if (hasPrStatusChanged(previousPrStatus, prStatus)) {
    void invalidatePrPaneTimelineForCheckout(queryClient, { serverId, cwd: prStatus.cwd });
  }
}

// requestId changes on every emission and carries no PR state.
function prStatusWithoutVolatileFields(
  prStatus: CheckoutPrStatusPayload,
): Omit<CheckoutPrStatusPayload, "requestId"> {
  const { requestId: _requestId, ...rest } = prStatus;
  return rest;
}

function hasPrStatusChanged(
  previous: CheckoutPrStatusPayload | undefined,
  next: CheckoutPrStatusPayload,
): boolean {
  if (!previous) {
    return true;
  }
  return !equal(prStatusWithoutVolatileFields(previous), prStatusWithoutVolatileFields(next));
}
