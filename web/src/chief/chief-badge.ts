import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import type { ChiefRuntimeStatus } from "@/protocol/messages";
import { formatThinkingOptionLabel } from "@/agent-controls/labels";
import { resolveAgentModelSelection } from "@/composer/agent-controls/utils";
import { filterSelectableModels } from "@/provider-selection/model-catalog";

function resolveProviderLabel(input: {
  provider: string;
  entry: ProviderSnapshotEntry | undefined;
}): string {
  if (!input.provider) return "PI";
  return (input.entry?.label?.trim() || input.provider).toUpperCase();
}

function fallbackModelLabel(configuredModel: string, defaultModelText: string): string {
  return configuredModel || defaultModelText;
}

function fallbackThinkingLabel(thinkingOptionId: string): string {
  return thinkingOptionId ? ` (${formatThinkingOptionLabel({ id: thinkingOptionId })})` : "";
}

interface EntryLabels {
  modelLabel: string;
  thinkingLabel: string;
}

function resolveEntryLabels(input: {
  entry: ProviderSnapshotEntry | undefined;
  configuredModel: string;
  thinkingOptionId: string;
  defaultModelText: string;
  isLoading: boolean;
}): EntryLabels {
  const fallback = {
    modelLabel: fallbackModelLabel(input.configuredModel, input.defaultModelText),
    thinkingLabel: fallbackThinkingLabel(input.thinkingOptionId),
  };
  if (!input.entry || input.isLoading) return fallback;
  const models = filterSelectableModels(input.entry.models ?? null);
  if (!models || models.length === 0) return fallback;
  const selection = resolveAgentModelSelection({
    models,
    runtimeModelId: input.configuredModel || null,
    configuredModelId: input.configuredModel || null,
    explicitThinkingOptionId: input.thinkingOptionId || null,
  });
  return {
    modelLabel: selection.displayModel || fallback.modelLabel,
    thinkingLabel: input.thinkingOptionId ? ` (${selection.displayThinking})` : "",
  };
}

export function resolveProviderBadgeText(input: {
  status: ChiefRuntimeStatus | null;
  entries: ProviderSnapshotEntry[] | undefined;
  isLoading: boolean;
  defaultModelText: string;
}): string {
  const status = input.status;
  const provider = status?.provider.trim() ?? "";
  const configuredModel = status?.model?.trim() ?? "";
  const thinkingOptionId = status?.thinkingOptionId?.trim() ?? "";
  const entry = provider
    ? input.entries?.find((candidate) => candidate.provider === provider)
    : undefined;
  const { modelLabel, thinkingLabel } = resolveEntryLabels({
    entry,
    configuredModel,
    thinkingOptionId,
    defaultModelText: input.defaultModelText,
    isLoading: input.isLoading,
  });
  const providerLabel = resolveProviderLabel({ provider, entry });
  return `${providerLabel} · ${modelLabel}${thinkingLabel}`;
}
