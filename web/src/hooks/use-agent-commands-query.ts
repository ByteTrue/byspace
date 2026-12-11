import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { useRetainedPanelActive } from "@/widgets/retained-panel";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { agentCommandsQueryKey, type AgentCommandsDraftConfig } from "@/hooks/agent-commands-query";

const DRAFT_COMMANDS_STALE_TIME = Number.POSITIVE_INFINITY;
const SESSION_COMMANDS_STALE_TIME = 60_000;

export interface AgentSlashCommand {
  name: string;
  description: string;
  argumentHint: string;
  kind?: string;
}

export type DraftCommandConfig = AgentCommandsDraftConfig;

interface ListAgentCommandsOptions {
  agentId: string;
  draftConfig?: DraftCommandConfig;
}

export interface AgentCommandsConnection {
  listCommands(options: ListAgentCommandsOptions): ReturnType<DaemonConnection["listCommands"]>;
}

// The daemon answers list_commands with this message when the agent exists but its
// provider has no command list (mock sessions, CLIs without slash commands). That is
// a legitimate empty result, not a lookup failure: throwing would flip the composer
// autocomplete into its error placeholder and hide the always-available app commands.
const UNSUPPORTED_COMMANDS_LISTING_PATTERN = /does not support listing commands/i;

export async function fetchAgentCommands(input: {
  connection: AgentCommandsConnection;
  agentId: string;
  draftConfig?: DraftCommandConfig;
}): Promise<AgentSlashCommand[]> {
  const response = await input.connection.listCommands({
    agentId: input.agentId,
    draftConfig: input.draftConfig,
  });
  if (response.error) {
    if (UNSUPPORTED_COMMANDS_LISTING_PATTERN.test(response.error)) {
      return [];
    }
    // Daemon-side failures (agent not found, provider unavailable, …) come back with
    // an empty commands array. Treating that as success would cache the empty list
    // and hide all provider skills until the query goes stale.
    throw new Error(response.error);
  }
  return response.commands as AgentSlashCommand[];
}

interface UseAgentCommandsQueryOptions {
  serverId: string;
  agentId: string;
  enabled?: boolean;
  draftConfig?: DraftCommandConfig;
}

export function resolveAgentCommandsQueryEnabled(input: {
  enabled: boolean;
  hasConnection: boolean;
  isConnected: boolean;
  agentId: string;
  draftConfig?: DraftCommandConfig;
}): boolean {
  if (
    !input.enabled ||
    !input.hasConnection ||
    !input.isConnected ||
    (!input.agentId && !input.draftConfig)
  ) {
    return false;
  }
  // Draft listings without a model return an empty list server-side (listDraftCommands
  // bails when the default model has not resolved yet). Gating here keeps the query
  // pending instead of caching an empty command list while provider models load.
  return input.draftConfig === undefined || !!input.draftConfig.model;
}

export function useAgentCommandsQuery({
  serverId,
  agentId,
  enabled = true,
  draftConfig,
}: UseAgentCommandsQueryOptions) {
  const { t } = useTranslation();
  const retainedPanelActive = useRetainedPanelActive();
  const queryEnabled = enabled && retainedPanelActive;
  const connection = useHostRuntimeConnection(serverId);
  const isConnected = useHostRuntimeIsConnected(serverId);

  const query = useQuery({
    queryKey: agentCommandsQueryKey({ serverId, agentId, draftConfig }),
    queryFn: async () => {
      if (!connection) {
        throw new Error(t("common.errors.daemonConnectionUnavailable"));
      }
      return fetchAgentCommands({ connection, agentId, draftConfig });
    },
    enabled: resolveAgentCommandsQueryEnabled({
      enabled: queryEnabled,
      hasConnection: !!connection,
      isConnected,
      agentId,
      draftConfig,
    }),
    staleTime: draftConfig ? DRAFT_COMMANDS_STALE_TIME : SESSION_COMMANDS_STALE_TIME,
    retry: 3,
    retryDelay: (attemptIndex) => Math.min(1000 * 2 ** attemptIndex, 5000),
  });

  // isPending is true when the query has never run yet (no cached data and not fetching)
  // isLoading is true when fetching and no data yet
  const isLoading = query.isPending || query.isLoading;

  return {
    commands: query.data ?? [],
    isLoading,
    isError: query.isError,
    error: query.error,
  };
}
