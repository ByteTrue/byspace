import { resolveFeatureValues } from "../feature-preferences";
import {
  findModelByReference,
  resolveLegacyAntigravitySelection,
  filterSelectableModels,
} from "@/provider-selection/model-catalog";
import type { QueryClient } from "@tanstack/react-query";
import { providersSnapshotQueryKey } from "@/data/providers-snapshot";
import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { getHostRuntimeStore, isHostRuntimeConnected } from "@/runtime/host-runtime";
import { useSessionStore, type Agent } from "@/stores/session-store";
import { normalizeAgentSnapshot } from "@/utils/agent-snapshots";
import {
  reconcileMaterializedProfileMode,
  toAgentConfigApply,
  type MaterializedAgentProfile,
} from "./materialize-profile";

function resolveLiveModel(
  profile: MaterializedAgentProfile,
  before: Agent,
  entry: ProviderSnapshotEntry,
  unavailable: string,
) {
  const models = filterSelectableModels(entry.models ?? null);
  const preference = resolveLegacyAntigravitySelection({ ...profile, models });
  const model = findModelByReference(
    models,
    preference.modelId || before.runtimeInfo?.model || before.model || "",
  );
  if (preference.modelId && (!before.capabilities.canSelectModel || !model))
    throw new Error(unavailable);
  if (
    preference.thinkingOptionId &&
    (!before.capabilities.canSelectThinking ||
      !model?.thinkingOptions?.some((option) => option.id === preference.thinkingOptionId))
  )
    throw new Error(unavailable);

  return { ...preference, modelId: preference.modelId ? (model?.id ?? "") : "" };
}

function resolveLiveSelection(
  profile: MaterializedAgentProfile,
  before: Agent,
  entry: ProviderSnapshotEntry,
  unavailable: string,
) {
  const preference = resolveLiveModel(profile, before, entry, unavailable);
  // Static mode inventories remain selectable even without dynamic discovery.
  const modes = (entry.modes ?? []).filter((mode) =>
    before.availableModes.some((live) => live.id === mode.id),
  );
  const healed = reconcileMaterializedProfileMode(
    profile,
    modes.map((mode) => mode.id),
  );
  if (!healed) throw new Error(unavailable);
  const featureValues = resolveFeatureValues({
    features: before.features ?? [],
    persistedFeatureValues: {},
    localFeatureValues: profile.featureValues,
  });
  return {
    ...healed,
    modelId: preference.modelId,
    thinkingOptionId: preference.thinkingOptionId,
    featureValues,
  };
}

function stillSelected(agent: Agent, selection: MaterializedAgentProfile) {
  return (
    (!selection.modelId || selection.modelId === (agent.model ?? agent.runtimeInfo?.model)) &&
    (!selection.modeId || selection.modeId === agent.currentModeId) &&
    (!selection.thinkingOptionId ||
      selection.thinkingOptionId ===
        (agent.thinkingOptionId ?? agent.runtimeInfo?.thinkingOptionId)) &&
    Object.entries(selection.featureValues).every(([id, value]) =>
      agent.features?.some((feature) => feature.id === id && feature.value === value),
    )
  );
}

interface LiveProfileInput {
  serverId: string;
  agentId: string;
  queryClient: QueryClient;
  profile: MaterializedAgentProfile;
  signal: AbortSignal;
  unavailable: string;
}

function liveTarget(input: LiveProfileInput) {
  const { serverId, agentId, profile, signal, unavailable } = input;
  const runtime = getHostRuntimeStore();
  const epoch = runtime.getSnapshot(serverId)?.connectionEpoch;
  const session = () => useSessionStore.getState().sessions[serverId];
  const connection = session()?.connection?.agent;
  const original = session()?.agents.get(agentId);
  if (!original?.workspaceId || !connection) throw new Error(unavailable);
  const { workspaceId, cwd } = original;
  function current() {
    const snapshot = runtime.getSnapshot(serverId);
    const state = session();
    if (!state?.serverInfo) return null;
    const agent = state.agents.get(agentId);
    const permissions = state.serverInfo.permissions;
    if (
      signal.aborted ||
      !isHostRuntimeConnected(snapshot) ||
      snapshot?.connectionEpoch !== epoch ||
      state.connection?.agent !== connection ||
      (permissions && !permissions.includes("workspace.write")) ||
      !state.workspaces.has(workspaceId) ||
      agent?.workspaceId !== workspaceId ||
      agent.cwd !== cwd ||
      agent.provider !== profile.provider ||
      agent.archivedAt
    )
      return null;
    return agent;
  }
  if (!current()) throw new Error(unavailable);
  async function read() {
    const result = await connection?.fetchAgent({ agentId });
    const agent = result?.agent;
    if (
      !result ||
      !agent ||
      !current() ||
      agent.id !== agentId ||
      agent.provider !== profile.provider ||
      agent.workspaceId !== workspaceId ||
      agent.cwd !== cwd ||
      agent.archivedAt
    )
      throw new Error(unavailable);
    return { ...normalizeAgentSnapshot(agent, serverId), projectPlacement: result.project };
  }
  async function reconcile() {
    const previous = current();
    if (!previous) throw new Error(unavailable);
    const fetched = await read();
    const latest = current();
    if (!latest) throw new Error(unavailable);
    if (
      fetched.updatedAt < latest.updatedAt ||
      (previous !== latest && fetched.updatedAt.getTime() === latest.updatedAt.getTime())
    )
      return latest;
    return runtime.acceptAgentSnapshot(serverId, fetched);
  }
  return { connection, read, current, reconcile };
}

export async function applyLiveProfile(input: LiveProfileInput) {
  const { queryClient, agentId, profile, serverId, unavailable } = input;
  const { connection, read, current, reconcile } = liveTarget(input);
  const before = await read();
  const latest = current();
  if (!latest || before.updatedAt < latest.updatedAt) throw new Error(unavailable);
  const catalog = queryClient.getQueryData<{ entries: ProviderSnapshotEntry[] }>(
    providersSnapshotQueryKey(serverId, before.cwd),
  );
  const entry = catalog?.entries.find((item) => item.provider === profile.provider);
  if (!entry?.enabled || entry.status !== "ready" || !entry.modes) throw new Error(unavailable);
  const selected = resolveLiveSelection(profile, before, entry, unavailable);
  const skipped =
    selected.modeId !== profile.modeId ||
    Object.keys(selected.featureValues).length !== Object.keys(profile.featureValues).length;
  const config = toAgentConfigApply(selected);
  if (!Object.keys(config).length) throw new Error(unavailable);
  let notice;
  try {
    notice = await connection.applyAgentConfig(agentId, config, {
      expectedProvider: profile.provider,
    });
  } catch (error) {
    // A rejected bundle can still have committed a prefix. Keep the original
    // refusal visible even if disconnect also prevents the follow-up read.
    await reconcile().catch(() => null);
    throw error;
  }
  // An independent change can finish while the Apply acknowledgement is in flight.
  // Remember only a selection the authoritative Agent still reports.
  const confirmed = await reconcile();
  if (!current() || !stillSelected(confirmed, selected)) throw new Error(unavailable);
  return { selected, notice, skipped };
}
