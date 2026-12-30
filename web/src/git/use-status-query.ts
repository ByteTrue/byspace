import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { checkoutStatusQueryKey } from "@/git/query-keys";
import { fetchCheckoutStatus } from "./checkout-status-cache";

export type { CheckoutStatusPayload } from "./checkout-status-cache";

export const CHECKOUT_STATUS_STALE_TIME = 15_000;

interface UseCheckoutStatusQueryOptions {
  serverId: string;
  cwd: string;
  enabled?: boolean;
}

export function useCheckoutStatusQuery({
  serverId,
  cwd,
  enabled = true,
}: UseCheckoutStatusQueryOptions) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const connection = useHostRuntimeConnection(serverId)?.workspaceGit ?? null;
  const isConnected = useHostRuntimeIsConnected(serverId);

  const query = useQuery({
    queryKey: checkoutStatusQueryKey(serverId, cwd),
    queryFn: async () => {
      if (!connection) {
        throw new Error(t("common.errors.daemonConnectionUnavailable"));
      }
      return await fetchCheckoutStatus({ queryClient, connection, serverId, cwd });
    },
    enabled: enabled && !!connection && isConnected && !!cwd,
    staleTime: Infinity,
    // Freshness is push-driven (checkout_status_update applied globally); with
    // staleTime: Infinity, refetchOnMount only fires after an explicit invalidation
    // (e.g. reconnect), which is exactly when the push stream may have been missed.
    refetchOnMount: true,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
  });

  return {
    status: query.data ?? null,
    isLoading: query.isLoading,
    isFetching: query.isFetching,
    isError: query.isError,
    error: query.error,
  };
}
