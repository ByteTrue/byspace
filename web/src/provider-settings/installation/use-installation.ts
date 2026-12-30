import { useId, useLayoutEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useFetchQuery } from "@/data/query";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { ProviderInstallationOperation } from "@/protocol/generated/domains/agent-payloads.gen";

export interface InstallationTarget {
  serverId: string;
  provider: string;
  connection: DaemonConnection;
  canManage: boolean;
}

function completedUpdate(operation: ProviderInstallationOperation | null | undefined) {
  return operation?.status === "succeeded" ? operation.id : null;
}

// The section remounts this observer when its saved launch or access changes.
export function useInstallation({ serverId, provider, connection, canManage }: InstallationTarget) {
  const observer = useId();
  const client = useQueryClient();
  const key = ["provider-installation", serverId, provider, observer];
  const operationKey = [...key, "operation"];
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      void client.cancelQueries({
        queryKey: ["provider-installation", serverId, provider, observer],
      });
    };
  }, [client, serverId, provider, observer]);

  const operation = useFetchQuery({
    queryKey: operationKey,
    queryFn: async ({ signal }) => {
      signal.throwIfAborted();
      const result = await connection.getProviderInstallationUpdate(provider);
      if (result.error) throw new Error(result.error);
      return result.operation ?? null;
    },
    gcTime: 0,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
    refetchInterval: (query) => (query.state.data?.status === "running" ? 500 : 3000),
  });
  // Success invalidates the daemon caches. Read in a fresh query so a pre-update
  // reply in flight cannot satisfy the new inspection or check.
  const success = completedUpdate(operation.data);
  const [completed, setCompleted] = useState<string | null>(null);
  if (success && success !== completed) setCompleted(success);
  const inspectionKey = [...key, "inspection", completed];
  const checkKey = [...key, "check", completed];

  async function inspect(refresh: boolean) {
    const result = await connection.inspectProviderInstallation({ provider, refresh });
    if (result.error) throw new Error(result.error);
    if (!result.installation) throw new Error("Missing installation response");
    return result.installation;
  }
  async function check(refresh: boolean) {
    const result = await connection.checkProviderInstallation({ provider, refresh });
    if (result.error) throw new Error(result.error);
    if (!result.check) throw new Error("Missing update check response");
    return result.check;
  }

  const inspection = useFetchQuery({
    queryKey: inspectionKey,
    queryFn: ({ signal }) => {
      signal.throwIfAborted();
      return inspect(false);
    },
    gcTime: 0,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  const checks = useFetchQuery({
    queryKey: checkKey,
    queryFn: ({ signal }) => {
      signal.throwIfAborted();
      return check(false);
    },
    enabled: inspection.data?.status === "installed",
    gcTime: 0,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });

  function canRefresh() {
    const latest = completedUpdate(
      client.getQueryData<ProviderInstallationOperation | null>(operationKey),
    );
    return mounted.current && (!latest || latest === completed);
  }
  const refresh = useMutation({
    retry: false,
    mutationFn: async () => {
      // fetchQuery would otherwise join an ordinary read and discard refresh=true.
      await client.cancelQueries({ queryKey: inspectionKey, exact: true });
      if (!canRefresh()) return;
      try {
        const installed = await client.fetchQuery({
          queryKey: inspectionKey,
          queryFn: ({ signal }) => {
            signal.throwIfAborted();
            return inspect(true);
          },
          staleTime: 0,
          retry: false,
        });
        if (installed.status !== "installed" || !canRefresh()) return;
        await client.cancelQueries({ queryKey: checkKey, exact: true });
        if (!canRefresh()) return;
        await client.fetchQuery({
          queryKey: checkKey,
          queryFn: ({ signal }) => {
            signal.throwIfAborted();
            return check(true);
          },
          staleTime: 0,
          retry: false,
        });
      } catch (error) {
        if (canRefresh()) throw error;
      }
    },
  });

  async function observeAfterAction() {
    if (!mounted.current) return;
    // A held observation may predate the mutation. Even after a lost reply,
    // wait for a fresh observation before allowing another explicit attempt.
    await client.cancelQueries({ queryKey: operationKey, exact: true });
    if (!mounted.current) return;
    await client.invalidateQueries({ queryKey: operationKey, exact: true });
  }
  const update = useMutation({
    retry: false,
    mutationFn: async () => {
      if (!mounted.current || !canManage) return;
      const result = await connection.updateProviderInstallation(provider);
      if (result.error) throw new Error(result.error);
    },
    onSettled: observeAfterAction,
  });
  const cancel = useMutation({
    retry: false,
    mutationFn: async (operationId: string) => {
      if (!mounted.current || !canManage) return;
      const result = await connection.cancelProviderInstallationUpdate(provider, operationId);
      if (result.error) throw new Error(result.error);
    },
    onSettled: observeAfterAction,
  });
  return { inspection, checks, operation, refresh, update, cancel };
}
