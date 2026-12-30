import type { DaemonConnection } from "../web/src/daemon/daemon-connection.js";
import type { MutableDaemonConfig } from "../web/src/protocol/messages.js";
import { DaemonRpcError } from "../web/src/rpc/error.js";
import {
  BySpaceClientError,
  type HostConfig,
  type HostInspection,
  type HostUsage,
  type ProviderCatalog,
  type ProviderChoice,
  type ProviderModel,
  type ProviderMode,
  type UsageReport,
} from "./index.js";

type CatalogPayload = Awaited<ReturnType<DaemonConnection["getProvidersSnapshot"]>>;
type UsagePayload = Awaited<ReturnType<DaemonConnection["listProviderAccountUsage"]>>;

export function createHostInspection(
  connection: DaemonConnection,
  subscribe: (attach: (notify: (callback: () => void) => void) => () => void) => () => void,
): HostInspection {
  function requireHost(): string {
    const id = connection.mcp.getLastServerInfoMessage()?.serverId;
    if (connection.isConnected && id) return id;
    throw new BySpaceClientError(
      "HOST_NOT_CONNECTED",
      "Connect to the selected BySpace Host first",
    );
  }

  async function request<T>(
    operation: (serverId: string) => Promise<T>,
    mutation = false,
  ): Promise<T> {
    const serverId = requireHost();
    try {
      return await operation(serverId);
    } catch (error) {
      if (error instanceof BySpaceClientError) throw error;
      if (error instanceof DaemonRpcError) {
        if (error.detail === "provider settings changed") {
          throw new BySpaceClientError(
            "STALE_CONFIG",
            "Provider settings changed. Read them again.",
          );
        }
        throw new BySpaceClientError("REQUEST_REFUSED", "The selected Host refused the request");
      }
      if (mutation) {
        throw new BySpaceClientError(
          "DELIVERY_UNCONFIRMED",
          "The Host did not confirm the operation. Read its current state before retrying.",
        );
      }
      throw new BySpaceClientError("HOST_REQUEST_FAILED", "Could not read the selected Host");
    }
  }

  return {
    config: {
      get: () => request(async (id) => safeConfig(id, (await connection.getDaemonConfig()).config)),
      renameProvider(input) {
        return request(async (serverId) => {
          const { provider, revision, label } = input;
          if (
            input.serverId !== serverId ||
            typeof provider !== "string" ||
            !provider ||
            typeof revision !== "string" ||
            !revision ||
            typeof label !== "string" ||
            !label.trim() ||
            label.includes("\0")
          ) {
            throw new BySpaceClientError(
              "INVALID_INPUT",
              "A Host-bound revision, Provider ID and label are required",
            );
          }
          const { config } = await connection.patchDaemonConfig(
            { providers: { [provider]: { label } } },
            undefined,
            { providerEdit: { serverId, provider, revision, kind: "rename", id: provider } },
          );
          return safeConfig(serverId, config);
        }, true);
      },
    },
    providers: {
      snapshot(options) {
        return request(async () =>
          safeCatalog(await connection.getProvidersSnapshot({ cwd: options?.cwd })),
        );
      },
      listModels(provider, options) {
        return request(async () => {
          const result = await connection.listProviderModels(provider, { cwd: options?.cwd });
          return requireCatalogResult(result, provider, result.models).map(model);
        });
      },
      listModes(provider, options) {
        return request(async () => {
          const result = await connection.listProviderModes(provider, { cwd: options?.cwd });
          return requireCatalogResult(result, provider, result.modes).map(mode);
        });
      },
      listControls(draft) {
        return request(async () => {
          const result = await connection.listProviderFeatures(draft);
          return requireCatalogResult(result, draft.provider, result.features).map((entry) =>
            Object.assign(
              choice(entry),
              entry.type === "toggle"
                ? { type: entry.type, value: entry.value }
                : { type: entry.type, value: entry.value, options: entry.options.map(choice) },
            ),
          );
        });
      },
      subscribe(listener) {
        return subscribe((notify) =>
          connection.on("providers_snapshot_update", ({ payload }) =>
            notify(() => {
              if (connection.isConnected) listener(safeCatalog(payload));
            }),
          ),
        );
      },
    },
    usage: {
      list(options) {
        const sourceId = options?.sourceId;
        return request(async (id) => {
          if (sourceId !== undefined) requireSourceId(sourceId);
          return safeUsage(id, await connection.listProviderAccountUsage({ sourceId }));
        });
      },
      refresh(sourceId) {
        return request(async (id) => {
          requireSourceId(sourceId);
          return safeUsage(
            id,
            await connection.listProviderAccountUsage({ sourceId, refresh: true }),
          );
        }, true);
      },
    },
  };
}

function requireSourceId(sourceId: string): void {
  if (typeof sourceId !== "string" || !sourceId || sourceId.trim() !== sourceId) {
    throw new BySpaceClientError("INVALID_INPUT", "An exact usage source ID is required");
  }
}

function requireCatalogResult<T>(
  result: { provider: string; error?: string | null },
  provider: string,
  items: T[] | undefined,
): T[] {
  if (result.error || result.provider !== provider) {
    throw new BySpaceClientError(
      "REQUEST_REFUSED",
      "The selected Host could not provide these options",
    );
  }
  return items ?? [];
}

function safeConfig(serverId: string, config: MutableDaemonConfig): HostConfig {
  return {
    serverId,
    providerRevision: config.providerRevision,
    providerOrder: config.providerOrder,
    providers: Object.entries(config.providers).map(([id, provider]) => {
      const credential = config.providerCredentials?.[id];
      return {
        id,
        label: typeof provider.label === "string" ? provider.label : undefined,
        enabled: provider.enabled,
        extends: typeof provider.extends === "string" ? provider.extends : undefined,
        shownModels: provider.shownModels,
        credentialPresent:
          credential?.serverId === serverId && credential.provider === id
            ? credential.present
            : undefined,
      };
    }),
  };
}

function choice({ id, label, description, isDefault }: ProviderChoice): ProviderChoice {
  return { id, label, description, isDefault };
}

function model(value: ProviderModel): ProviderModel {
  return {
    ...choice(value),
    provider: value.provider,
    isSelectable: value.isSelectable,
    defaultThinkingOptionId: value.defaultThinkingOptionId,
    thinkingOptions: value.thinkingOptions?.map(choice),
  };
}

function mode(value: ProviderMode): ProviderMode {
  return {
    ...choice(value),
    permissionTier: value.permissionTier,
    isUnattended: value.isUnattended,
  };
}

function safeCatalog({
  cwd,
  generatedAt,
  entries,
}: Pick<CatalogPayload, "cwd" | "generatedAt" | "entries">): ProviderCatalog {
  return {
    cwd,
    generatedAt,
    entries: entries.map((entry) => ({
      provider: entry.provider,
      label: entry.label,
      enabled: entry.enabled,
      status: entry.status,
      models: entry.models?.map(model),
      modes: entry.modes?.map(mode),
      defaultModeId: entry.defaultModeId,
      modelsStale: entry.modelsStale,
    })),
  };
}

function report(value: UsageReport): UsageReport {
  return {
    accountId: value.accountId,
    accountLabel: value.accountLabel,
    providerId: value.providerId,
    displayName: value.displayName,
    status: value.status,
    planLabel: value.planLabel,
    sourceLabel: value.sourceLabel,
    fetchedAt: value.fetchedAt,
    windows: value.windows.map(
      ({ id, label, shortLabel, usedPct, remainingPct, resetsAt, durationSeconds }) => ({
        id,
        label,
        shortLabel,
        usedPct,
        remainingPct,
        resetsAt,
        durationSeconds,
      }),
    ),
    balances: value.balances?.map(({ id, label, unit, used, remaining, limit, resetsAt }) => ({
      id,
      label,
      unit,
      used,
      remaining,
      limit,
      resetsAt,
    })),
  };
}

function safeUsage(serverId: string, payload: UsagePayload): HostUsage {
  if (payload.providers.some((entry) => entry.hostId !== serverId)) {
    throw new BySpaceClientError("HOST_REQUEST_FAILED", "Usage belongs to a different Host");
  }
  return {
    fetchedAt: payload.fetchedAt,
    providers: payload.providers.map((entry) => ({
      ...report(entry),
      id: entry.id,
      sourceId: entry.sourceId,
      hostId: entry.hostId,
      refresh: entry.refresh,
      lastSuccessful: entry.lastSuccessful && report(entry.lastSuccessful),
    })),
  };
}
