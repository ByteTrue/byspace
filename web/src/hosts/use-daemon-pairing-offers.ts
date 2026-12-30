import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { useDaemonConfig } from "@/hooks/use-daemon-config";
import { useFetchQuery } from "@/data/query";
import { daemonPairingOfferQueryKey } from "@/data/daemon-pairing";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import { enableOfficialRelayEndpoint } from "@/hosts/relay-endpoints";

export interface UseDaemonPairingOffersInput {
  serverId: string;
  enabled: boolean;
  connectionEpoch?: number;
  staleTimeMs?: number;
  retry?: number;
}

export function useDaemonPairingOffers(input: UseDaemonPairingOffersInput) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(input.serverId);
  return useFetchQuery({
    queryKey:
      input.connectionEpoch === undefined
        ? daemonPairingOfferQueryKey(input.serverId)
        : [...daemonPairingOfferQueryKey(input.serverId), input.connectionEpoch],
    queryFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      return connection.getDaemonPairingOffer();
    },
    enabled: Boolean(connection && input.enabled),
    dataShape: "value",
    staleTimeMs: input.staleTimeMs ?? 0,
    retry: input.retry ?? 1,
  });
}

export interface UseEnableOfficialRelayInput {
  serverId: string;
  onEnabled?: () => Promise<unknown> | unknown;
}

export function useEnableOfficialRelay(input: UseEnableOfficialRelayInput) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(input.serverId);
  const { config, patchConfig } = useDaemonConfig(input.serverId);
  return useMutation({
    mutationFn: async () => {
      if (!connection) throw new Error(t("workspace.terminal.hostDisconnected"));
      const currentConfig = config ?? (await connection.getDaemonConfig()).config;
      const next = await patchConfig({
        relayEndpoints: enableOfficialRelayEndpoint(currentConfig.relayEndpoints),
      });
      await input.onEnabled?.();
      return next;
    },
  });
}
