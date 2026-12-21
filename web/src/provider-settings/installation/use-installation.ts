import { useEffect } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useFetchQuery } from "@/data/query";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";

export function useInstallation({
  serverId,
  provider,
  enabled,
}: {
  serverId: string;
  provider: string;
  enabled: boolean;
}) {
  const connection = useHostRuntimeConnection(serverId);
  const client = useQueryClient();
  const key = ["provider-installation", serverId, provider];
  const inspectionKey = [...key, "inspection"];
  const checkKey = [...key, "check"];
  const operationKey = [...key, "operation"];
  const active = enabled && connection !== null;
  async function inspect(refresh: boolean) {
    if (!connection) throw new Error("Host connection is unavailable");
    const result = await connection.inspectProviderInstallation(provider, refresh);
    if (result.error) throw new Error(result.error);
    if (!result.installation) throw new Error("Missing installation response");
    return result.installation;
  }
  async function check(refresh: boolean) {
    if (!connection) throw new Error("Host connection is unavailable");
    const result = await connection.checkProviderInstallation(provider, refresh);
    if (result.error) throw new Error(result.error);
    if (!result.check) throw new Error("Missing update check response");
    return result.check;
  }
  const inspection = useFetchQuery({
    queryKey: inspectionKey,
    queryFn: () => inspect(false),
    enabled: active,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  const checks = useFetchQuery({
    queryKey: checkKey,
    queryFn: () => check(false),
    enabled: active && inspection.data?.status === "installed",
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  const operation = useFetchQuery({
    queryKey: operationKey,
    queryFn: async () => {
      if (!connection) throw new Error("Host connection is unavailable");
      const result = await connection.getProviderInstallationUpdate(provider);
      if (result.error) throw new Error(result.error);
      return result.operation ?? null;
    },
    enabled: active,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
    refetchInterval: (query) => (query.state.data?.status === "running" ? 500 : 3000),
  });
  const operationId = operation.data?.id;
  const status = operation.data?.status;
  useEffect(() => {
    if (status !== "succeeded") return;
    void client.invalidateQueries(
      {
        queryKey: ["provider-installation", serverId, provider, "inspection"],
      },
      { cancelRefetch: false },
    );
    void client.invalidateQueries(
      {
        queryKey: ["provider-installation", serverId, provider, "check"],
      },
      { cancelRefetch: false },
    );
  }, [client, operationId, status, serverId, provider]);
  const refresh = useMutation({
    mutationFn: async () => {
      // fetchQuery otherwise joins an ordinary in-flight read and discards refresh=true.
      await client.cancelQueries({ queryKey: inspectionKey, exact: true });
      const installed = await client.fetchQuery({
        queryKey: inspectionKey,
        queryFn: () => inspect(true),
        staleTime: 0,
      });
      if (installed.status === "installed") {
        await client.cancelQueries({ queryKey: checkKey, exact: true });
        await client.fetchQuery({ queryKey: checkKey, queryFn: () => check(true), staleTime: 0 });
      }
    },
  });
  const update = useMutation({
    mutationFn: async () => {
      if (!connection) throw new Error("Host connection is unavailable");
      const result = await connection.updateProviderInstallation(provider);
      if (result.error) throw new Error(result.error);
      return result.operation ?? null;
    },
    onSuccess: (value) => client.setQueryData(operationKey, value),
  });
  const cancel = useMutation({
    mutationFn: async () => {
      if (!connection || !operation.data) throw new Error("No update to cancel");
      const result = await connection.cancelProviderInstallationUpdate(provider, operation.data.id);
      if (result.error) throw new Error(result.error);
    },
    onSuccess: () => client.invalidateQueries({ queryKey: operationKey }),
  });
  return { inspection, checks, operation, refresh, update, cancel };
}
