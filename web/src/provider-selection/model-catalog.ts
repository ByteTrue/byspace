import type { AgentModelDefinition } from "@/protocol/agent-types";

export function findModelByReference(
  models: AgentModelDefinition[] | null,
  modelId: string,
): AgentModelDefinition | null {
  if (!models || models.length === 0) return null;
  const normalizedModelId = modelId.trim();
  if (!normalizedModelId) return null;
  return (
    models.find((model) => model.id === normalizedModelId) ??
    models.find((model) => model.aliases?.includes(normalizedModelId)) ??
    null
  );
}

interface ModelThinkingSelection {
  modelId: string;
  thinkingOptionId: string;
}

// Older Antigravity profiles stored effort in the model ID. An advertised exact ID
// (including a genuine -high model) always wins; only the base model's own levels apply.
export function resolveLegacyAntigravitySelection(input: {
  provider: string;
  models: readonly AgentModelDefinition[] | null;
  modelId: string;
  thinkingOptionId: string;
}): ModelThinkingSelection {
  const { provider, models, modelId, thinkingOptionId } = input;
  const selection = { modelId, thinkingOptionId };
  if (provider !== "agy" || !models) return selection;
  const exact = models.some((model) => model.id === modelId || model.aliases?.includes(modelId));
  if (exact) return selection;
  const legacy = /^(.*)-(xhigh|high|medium|low|minimal)$/.exec(modelId);
  if (!legacy) return selection;
  const base = models.find((model) => model.id === legacy[1]);
  if (!base) return selection;
  const supported = base.thinkingOptions?.some((option) => option.id === legacy[2]);
  return {
    modelId: base.id,
    thinkingOptionId: thinkingOptionId || (supported ? legacy[2] : ""),
  };
}

export function filterSelectableModels(
  models: AgentModelDefinition[] | null,
): AgentModelDefinition[] | null {
  return models?.filter((model) => model.isSelectable !== false) ?? null;
}
