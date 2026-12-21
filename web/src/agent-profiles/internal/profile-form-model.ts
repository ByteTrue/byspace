import type {
  AgentFeature,
  AgentMode,
  AgentModelDefinition,
  AgentSelectOption,
  ProviderSnapshotEntry,
} from "@/protocol/agent-types";
import {
  DEFAULT_AGENT_PROFILE_TIER,
  type AgentProfile,
  type AgentProfileTier,
  resolveAgentProfileTier,
} from "@/protocol/messages";
import { formatAgentModeLabel, formatThinkingOptionLabel } from "@/agent-controls/labels";
import {
  applyFeatureValues,
  resolveOwnedFeatureValues,
  withLegacyUltracode,
  withoutLostFeatureValues,
} from "@/agent-profiles/feature-preferences";
import {
  filterSelectableModels,
  resolveLegacyAntigravitySelection,
  resolveLegacyUltracodeThinking,
} from "@/provider-selection/model-catalog";
import { formatShortModelLabel } from "./profile-summary";

export interface AgentProfileValue {
  name: string;
  provider: string;
  tier?: AgentProfileTier;
  icon?: string;
  color?: string;
  notes?: string;
  systemPrompt?: string;
  model?: string;
  modeId?: string;
  thinkingOptionId?: string;
  options?: Record<string, string | boolean>;
  featureValues?: Record<string, unknown>;
}

export interface AgentProfileFormDisplay {
  label: string;
  description?: string;
}

export interface AgentProfileFormOption {
  id: string;
  value: string;
  label: string;
  description?: string;
  testID: string;
}

export interface AgentProfileUnifiedModelOption {
  id: string;
  value: string;
  provider: string;
  providerLabel: string;
  modelId: string;
  modelLabel: string;
  label: string;
  description?: string;
  testID: string;
}

export interface AgentProfileSeed {
  provider: string;
  modelId?: string;
  name?: string;
}

export interface AgentProfileFormSnapshot {
  mode: "create" | "edit";
  profile?: AgentProfile;
  seed?: AgentProfileSeed;
  /** Optional synchronous catalog so the first render is already resolved. */
  entries?: readonly ProviderSnapshotEntry[];
}

export interface AgentProfileFeatureRequest {
  provider: string;
  model?: string;
  modeId?: string;
  thinkingOptionId?: string;
}

export type AgentProfileResolutionStatus = "idle" | "pending" | "complete";

export interface AgentProfileFormDisclosure {
  showModelField: boolean;
  showModeField: boolean;
  showThinkingField: boolean;
  showFeaturesField: boolean;
}

export interface AgentProfileFormState {
  mode: "create" | "edit";
  name: string;
  icon: string;
  color: string;
  notes: string;
  systemPrompt: string;
  provider: string;
  modelId: string;
  modeId: string;
  thinkingOptionId: string;
  tier: AgentProfileTier;
  featureValues: Record<string, unknown>;
  drawnFeatureIds: ReadonlySet<string>;
  availableFeatures: AgentFeature[];

  providerOptions: AgentProfileFormOption[];
  modelOptions: AgentProfileFormOption[];
  unifiedModelOptions: AgentProfileUnifiedModelOption[];
  modeOptions: AgentProfileFormOption[];
  thinkingOptions: AgentProfileFormOption[];
  features: AgentFeature[];

  providerDisplay: AgentProfileFormDisplay | null;
  modelDisplay: AgentProfileFormDisplay | null;
  modeDisplay: AgentProfileFormDisplay | null;
  thinkingDisplay: AgentProfileFormDisplay | null;

  catalogResolution: AgentProfileResolutionStatus;
  featureResolution: AgentProfileResolutionStatus;
  featureRequest: AgentProfileFeatureRequest | null;
  featureRequestKey: string | null;

  disclosure: AgentProfileFormDisclosure;
  isSubmitting: boolean;
  submitError: string | null;
  canSubmit: boolean;
  isDirty: boolean;
  /** Monotonic counter of user-initiated field mutations; ignores catalog hydration. */
  draftRevision: number;
  submitValue: AgentProfileValue | null;
}

export interface AgentProfileFormModel {
  getState: () => AgentProfileFormState;
  subscribe: (listener: () => void) => () => void;
  close: () => void;
  /** Late input: the host-scoped provider catalog. Never touches selections. */
  applyProviderCatalog: (entries: readonly ProviderSnapshotEntry[]) => void;
  /** Late input: the feature list for one request. Stale keys are ignored. */
  applyFeatures: (requestKey: string, features: readonly AgentFeature[]) => void;
  /** Resolve a request that produced no usable features (provider error). */
  applyFeaturesUnavailable: (requestKey: string) => void;
  setName: (value: string) => void;
  setAppearance: (value: { icon: string; color: string }) => void;
  setNotes: (value: string) => void;
  setSystemPrompt: (value: string) => void;
  setProvider: (providerId: string, display: AgentProfileFormDisplay) => void;
  setModel: (modelId: string, display: AgentProfileFormDisplay | null) => void;
  /** Combined provider + model selection used by the unified model picker. */
  setProviderModel: (
    providerId: string,
    modelId: string,
    display?: {
      provider?: AgentProfileFormDisplay | null;
      model?: AgentProfileFormDisplay | null;
    },
  ) => void;
  setMode: (modeId: string, display: AgentProfileFormDisplay | null) => void;
  setThinking: (thinkingOptionId: string, display: AgentProfileFormDisplay | null) => void;
  setTier: (tier: AgentProfileTier) => void;
  setFeatureValue: (featureId: string, value: unknown) => void;
  setSubmitting: (value: boolean) => void;
  setSubmitError: (value: string | null) => void;
}

function findEntry(
  entries: readonly ProviderSnapshotEntry[],
  provider: string,
): ProviderSnapshotEntry | null {
  if (!provider) {
    return null;
  }
  return entries.find((entry) => entry.provider === provider) ?? null;
}

function resolveModels(
  entries: readonly ProviderSnapshotEntry[],
  provider: string,
): AgentModelDefinition[] {
  return filterSelectableModels(findEntry(entries, provider)?.models ?? null) ?? [];
}

function resolveModes(entries: readonly ProviderSnapshotEntry[], provider: string): AgentMode[] {
  return findEntry(entries, provider)?.modes ?? [];
}

function resolveEffectiveModel(
  models: readonly AgentModelDefinition[],
  modelId: string,
): AgentModelDefinition | null {
  const trimmed = modelId.trim();
  if (trimmed) {
    return models.find((model) => model.id === trimmed) ?? null;
  }
  return models.find((model) => model.isDefault) ?? models[0] ?? null;
}

function resolveThinkingOptions(
  entries: readonly ProviderSnapshotEntry[],
  provider: string,
  modelId: string,
): AgentSelectOption[] {
  return resolveEffectiveModel(resolveModels(entries, provider), modelId)?.thinkingOptions ?? [];
}

function formOption(input: {
  id: string;
  label: string;
  description: string | undefined;
  testID: string;
}): AgentProfileFormOption {
  return {
    id: input.id,
    value: input.id,
    label: input.label,
    ...(input.description ? { description: input.description } : {}),
    testID: input.testID,
  };
}

function buildProviderOptions(entries: readonly ProviderSnapshotEntry[]): AgentProfileFormOption[] {
  return entries
    .filter((entry) => entry.enabled)
    .map((entry) =>
      formOption({
        id: entry.provider,
        label: entry.label ?? entry.provider,
        description: entry.description,
        testID: `agent-profile-provider-option-${entry.provider}`,
      }),
    );
}

function buildModelOptions(models: readonly AgentModelDefinition[]): AgentProfileFormOption[] {
  return models.map((model) =>
    formOption({
      id: model.id,
      label: model.label,
      description: model.description ?? model.id,
      testID: `agent-profile-model-option-${model.id}`,
    }),
  );
}

function buildUnifiedModelOptions(
  entries: readonly ProviderSnapshotEntry[],
): AgentProfileUnifiedModelOption[] {
  const result: AgentProfileUnifiedModelOption[] = [];
  for (const entry of entries) {
    if (!entry.enabled) {
      continue;
    }
    const providerLabel = entry.label ?? entry.provider;
    const models = filterSelectableModels(entry.models ?? null) ?? [];
    if (models.length === 0) {
      const value = `${entry.provider}::`;
      result.push({
        id: value,
        value,
        provider: entry.provider,
        providerLabel,
        modelId: "",
        modelLabel: providerLabel,
        label: providerLabel,
        ...(entry.description ? { description: entry.description } : {}),
        testID: `agent-profile-unified-model-option-${entry.provider}`,
      });
      continue;
    }
    for (const model of models) {
      const value = `${entry.provider}::${model.id}`;
      const shortModelLabel = formatShortModelLabel(model.label).name;
      result.push({
        id: value,
        value,
        provider: entry.provider,
        providerLabel,
        modelId: model.id,
        modelLabel: shortModelLabel,
        label: `${shortModelLabel} · ${providerLabel}`,
        description: model.description ?? model.id,
        testID: `agent-profile-unified-model-option-${entry.provider}-${model.id}`,
      });
    }
  }
  return result;
}

function buildModeOptions(modes: readonly AgentMode[]): AgentProfileFormOption[] {
  return modes.map((mode) =>
    formOption({
      id: mode.id,
      label: formatAgentModeLabel(mode),
      description: mode.description,
      testID: `agent-profile-mode-option-${mode.id}`,
    }),
  );
}

function buildThinkingOptions(options: readonly AgentSelectOption[]): AgentProfileFormOption[] {
  return options.map((option) =>
    formOption({
      id: option.id,
      label: formatThinkingOptionLabel(option),
      description: option.description,
      testID: `agent-profile-thinking-option-${option.id}`,
    }),
  );
}

function defaultModelId(models: readonly AgentModelDefinition[]): string {
  return models.find((model) => model.isDefault)?.id ?? models[0]?.id ?? "";
}

function defaultModeId(entry: ProviderSnapshotEntry | null, modes: readonly AgentMode[]): string {
  return entry?.defaultModeId ?? modes[0]?.id ?? "";
}

function defaultThinkingOptionId(model: AgentModelDefinition | null): string {
  const options = model?.thinkingOptions ?? [];
  return (
    model?.defaultThinkingOptionId ??
    options.find((option) => option.isDefault)?.id ??
    options[0]?.id ??
    ""
  );
}

/**
 * Builds a ready-to-save profile synchronously from a seed (or the host's first
 * enabled provider + default model when no seed is passed). Used by the 1-tap
 * "Save as profile" action in the model picker and the instant "+ New" button
 * on the Agent profiles page so creating a profile never requires a pre-creation
 * modal.
 */
function resolveSeedEntry(
  entries: readonly ProviderSnapshotEntry[],
  seedProvider: string,
): ProviderSnapshotEntry | null {
  if (seedProvider) {
    const matched = findEntry(entries, seedProvider);
    if (matched) return matched;
  }
  return entries.find((entry) => entry.enabled) ?? entries[0] ?? null;
}

function resolvePreferredOptionId(
  preferred: string | undefined,
  options: readonly { id: string }[],
  fallback: string,
): string {
  const trimmed = preferred?.trim() ?? "";
  return trimmed && options.some((opt) => opt.id === trimmed) ? trimmed : fallback;
}

function resolveInstantProfileName(input: {
  seedName?: string;
  models: readonly AgentModelDefinition[];
  effectiveModel: AgentModelDefinition | null;
  modelId: string;
  fallbackName?: string;
  entryLabel?: string;
  provider: string;
}): string {
  const rawModelLabel =
    input.models.find((candidate) => candidate.id === input.modelId)?.label ??
    input.effectiveModel?.label ??
    input.modelId;
  const shortModel = formatShortModelLabel(rawModelLabel).name;
  return (
    input.seedName?.trim() ||
    shortModel ||
    input.fallbackName?.trim() ||
    input.entryLabel ||
    input.provider
  );
}

export function buildInstantAgentProfile(input: {
  seed?: AgentProfileSeed;
  entries?: readonly ProviderSnapshotEntry[];
  fallbackName?: string;
  preferredModeId?: string;
  preferredThinkingOptionId?: string;
}): AgentProfileValue | null {
  const entries = input.entries ?? [];
  const seedProvider = input.seed?.provider?.trim() ?? "";
  const entry = resolveSeedEntry(entries, seedProvider);
  const provider = seedProvider || entry?.provider || "";
  if (!provider) {
    return null;
  }

  const models = resolveModels(entries, provider);
  const modes = resolveModes(entries, provider);
  const modelId = input.seed?.modelId?.trim() || defaultModelId(models);
  const effectiveModel = resolveEffectiveModel(models, modelId);
  const modeId = resolvePreferredOptionId(
    input.preferredModeId,
    modes,
    defaultModeId(entry, modes),
  );
  const thinkingOptionId = resolvePreferredOptionId(
    input.preferredThinkingOptionId,
    effectiveModel?.thinkingOptions ?? [],
    defaultThinkingOptionId(effectiveModel),
  );
  const name = resolveInstantProfileName({
    seedName: input.seed?.name,
    models,
    effectiveModel,
    modelId,
    fallbackName: input.fallbackName,
    entryLabel: entry?.label,
    provider,
  });

  const value: AgentProfileValue = {
    name,
    provider,
    tier: DEFAULT_AGENT_PROFILE_TIER,
  };
  if (modelId) value.model = modelId;
  if (modeId) value.modeId = modeId;
  if (thinkingOptionId) value.thinkingOptionId = thinkingOptionId;
  return value;
}

function seedSelections(
  next: AgentProfileFormState,
  input: {
    entry: ProviderSnapshotEntry | null;
    models: readonly AgentModelDefinition[];
    modes: readonly AgentMode[];
  },
): AgentProfileFormState {
  const selection = resolveLegacyAntigravitySelection({
    provider: next.provider,
    models: input.models,
    modelId: next.modelId,
    thinkingOptionId: next.thinkingOptionId,
  });
  const modelId = selection.modelId || defaultModelId(input.models);
  const modeId = next.modeId || defaultModeId(input.entry, input.modes);
  const thinkingOptionId =
    selection.thinkingOptionId ||
    defaultThinkingOptionId(resolveEffectiveModel(input.models, modelId));
  if (
    modelId === next.modelId &&
    modeId === next.modeId &&
    thinkingOptionId === next.thinkingOptionId
  ) {
    return next;
  }
  return { ...next, modelId, modeId, thinkingOptionId };
}

function refineDisplay(
  current: AgentProfileFormDisplay | null,
  selectedId: string,
  resolvedLabel: string | null,
): AgentProfileFormDisplay | null {
  if (!selectedId) {
    return null;
  }
  if (resolvedLabel) {
    return { label: resolvedLabel };
  }
  return current ?? { label: selectedId };
}

function buildFeatureRequest(state: AgentProfileFormState): AgentProfileFeatureRequest | null {
  if (!state.provider) {
    return null;
  }
  return {
    provider: state.provider,
    ...(state.modelId ? { model: state.modelId } : {}),
    ...(state.modeId ? { modeId: state.modeId } : {}),
    ...(state.thinkingOptionId ? { thinkingOptionId: state.thinkingOptionId } : {}),
  };
}

export function buildFeatureRequestKey(request: AgentProfileFeatureRequest | null): string | null {
  if (!request) {
    return null;
  }
  return [
    request.provider,
    request.model ?? "",
    request.modeId ?? "",
    request.thinkingOptionId ?? "",
  ].join("|");
}

function buildFormDisclosure(
  state: AgentProfileFormState,
  modelCount: number,
  modeCount: number,
  thinkingCount: number,
  featureCount: number,
): AgentProfileFormDisclosure {
  const hasProvider = Boolean(state.provider);
  return {
    showModelField: hasProvider && (modelCount > 0 || Boolean(state.modelId)),
    showModeField: hasProvider && (modeCount > 0 || Boolean(state.modeId)),
    showThinkingField: hasProvider && (thinkingCount > 0 || Boolean(state.thinkingOptionId)),
    showFeaturesField: hasProvider && featureCount > 0,
  };
}

function resolveSelectionDisplays(input: {
  current: AgentProfileFormState;
  entry: ProviderSnapshotEntry | null;
  modelDef: AgentModelDefinition | null;
  providerId: string;
  modelId: string;
  providerChanged: boolean;
  display?: { provider?: AgentProfileFormDisplay | null; model?: AgentProfileFormDisplay | null };
}): {
  providerDisplay: AgentProfileFormDisplay | null;
  modelDisplay: AgentProfileFormDisplay | null;
} {
  let fallbackProviderDisplay = input.current.providerDisplay;
  if (input.entry?.label) {
    fallbackProviderDisplay = { label: input.entry.label };
  } else if (input.providerChanged) {
    fallbackProviderDisplay = { label: input.providerId };
  }

  let fallbackModelDisplay: AgentProfileFormDisplay | null = null;
  if (input.modelDef?.label) {
    fallbackModelDisplay = { label: input.modelDef.label };
  } else if (input.modelId) {
    fallbackModelDisplay = { label: input.modelId };
  }

  return {
    providerDisplay: input.display?.provider ?? fallbackProviderDisplay,
    modelDisplay: input.display?.model ?? fallbackModelDisplay,
  };
}

function applyProviderModelSelection(
  current: AgentProfileFormState,
  entries: readonly ProviderSnapshotEntry[],
  providerId: string,
  modelId: string,
  display:
    | { provider?: AgentProfileFormDisplay | null; model?: AgentProfileFormDisplay | null }
    | undefined,
  nameTouchedByUser: boolean,
): AgentProfileFormState {
  const providerChanged = current.provider !== providerId;
  const modelChanged = current.modelId !== modelId;
  if (!providerChanged && !modelChanged) {
    return current;
  }
  const entry = findEntry(entries, providerId);
  const models = resolveModels(entries, providerId);
  const modelDef = models.find((candidate) => candidate.id === modelId) ?? null;
  const { providerDisplay, modelDisplay } = resolveSelectionDisplays({
    current,
    entry,
    modelDef,
    providerId,
    modelId,
    providerChanged,
    display,
  });

  const nextThinking = resolveThinkingOptions(entries, providerId, modelId);
  const keepsThinking =
    !providerChanged &&
    current.thinkingOptionId.length > 0 &&
    nextThinking.some((option) => option.id === current.thinkingOptionId);

  const rawSuggestedName = modelDisplay?.label ?? modelDef?.label ?? providerDisplay?.label ?? "";
  const suggestedName = formatShortModelLabel(rawSuggestedName).name;
  const nextName =
    current.mode === "create" && !nameTouchedByUser && suggestedName ? suggestedName : current.name;

  const featureState = providerChanged
    ? { featureValues: {}, drawnFeatureIds: new Set<string>(), availableFeatures: [] }
    : current;

  return {
    ...current,
    name: nextName,
    provider: providerId,
    providerDisplay,
    modelId,
    modelDisplay,
    modeId: providerChanged ? "" : current.modeId,
    modeDisplay: providerChanged ? null : current.modeDisplay,
    thinkingOptionId: keepsThinking ? current.thinkingOptionId : "",
    thinkingDisplay: keepsThinking ? current.thinkingDisplay : null,
    featureValues: featureState.featureValues,
    drawnFeatureIds: featureState.drawnFeatureIds,
    availableFeatures: featureState.availableFeatures,
  };
}

function draftValue(
  state: AgentProfileFormState,
  models: readonly AgentModelDefinition[],
): AgentProfileValue {
  const name = state.name.trim();
  const notes = state.notes.trim();
  const systemPrompt = state.systemPrompt.trim();
  const ownedValues = withoutLostFeatureValues(
    state.featureValues,
    state.drawnFeatureIds,
    state.availableFeatures,
  );
  const featureValues = resolveOwnedFeatureValues(ownedValues, state.availableFeatures);
  const thinkingOptionId = resolveLegacyUltracodeThinking({
    model: resolveEffectiveModel(models, state.modelId),
    thinkingOptionId: state.thinkingOptionId,
    features: state.availableFeatures,
  });
  return {
    name,
    ...(state.icon ? { icon: state.icon } : {}),
    ...(state.color ? { color: state.color } : {}),
    provider: state.provider,
    ...(state.modelId ? { model: state.modelId } : {}),
    ...(state.modeId ? { modeId: state.modeId } : {}),
    ...(thinkingOptionId ? { thinkingOptionId } : {}),
    tier: state.tier,
    ...(Object.keys(featureValues).length > 0 ? { featureValues } : {}),
    ...(notes ? { notes } : {}),
    ...(systemPrompt ? { systemPrompt } : {}),
  };
}

function resolveFeatureStatus(
  featureRequestKey: string | null,
  featuresAreCurrent: boolean,
): AgentProfileResolutionStatus {
  if (featureRequestKey === null) {
    return "idle";
  }
  return featuresAreCurrent ? "complete" : "pending";
}

const BLANK_PROFILE: AgentProfileValue = { name: "", provider: "" };

function seedDisplay(value: string | undefined): AgentProfileFormDisplay | null {
  return value ? { label: value } : null;
}

function buildInitialState(snapshot: AgentProfileFormSnapshot): AgentProfileFormState {
  const profile = snapshot.profile ?? BLANK_PROFILE;
  const seed = snapshot.mode === "create" ? snapshot.seed : undefined;
  const name = seed?.name ?? profile.name;
  const provider = seed?.provider ?? profile.provider;
  const modelId = seed?.modelId ?? profile.model ?? "";
  return {
    mode: snapshot.mode,
    name,
    icon: profile.icon ?? "",
    color: profile.color ?? "",
    notes: profile.notes ?? "",
    systemPrompt: profile.systemPrompt ?? "",
    provider,
    modelId,
    modeId: profile.modeId ?? "",
    thinkingOptionId: profile.thinkingOptionId ?? "",
    tier: resolveAgentProfileTier(snapshot.mode === "edit" ? snapshot.profile : undefined),
    featureValues: { ...profile.featureValues },
    drawnFeatureIds: new Set(),
    availableFeatures: [],
    providerOptions: [],
    modelOptions: [],
    unifiedModelOptions: [],
    modeOptions: [],
    thinkingOptions: [],
    features: [],
    providerDisplay: seedDisplay(provider),
    modelDisplay: seedDisplay(modelId),
    modeDisplay: seedDisplay(profile.modeId),
    thinkingDisplay: seedDisplay(profile.thinkingOptionId),
    catalogResolution: "idle",
    featureResolution: "idle",
    featureRequest: null,
    featureRequestKey: null,
    disclosure: {
      showModelField: false,
      showModeField: false,
      showThinkingField: false,
      showFeaturesField: false,
    },
    isSubmitting: false,
    submitError: null,
    canSubmit: false,
    isDirty: false,
    draftRevision: 0,
    submitValue: null,
  };
}

function shallowEqualFeatureValues(
  a: Record<string, unknown> | undefined,
  b: Record<string, unknown> | undefined,
): boolean {
  const left = a ?? {};
  const right = b ?? {};
  const leftKeys = Object.keys(left);
  const rightKeys = Object.keys(right);
  if (leftKeys.length !== rightKeys.length) {
    return false;
  }
  return leftKeys.every((key) => left[key] === right[key]);
}

function normalizeComparableProfileValue(value: AgentProfileValue): string {
  return JSON.stringify([
    value.name,
    value.icon ?? "",
    value.color ?? "",
    value.provider,
    value.model ?? "",
    value.modeId ?? "",
    value.thinkingOptionId ?? "",
    value.tier ?? DEFAULT_AGENT_PROFILE_TIER,
    value.notes ?? "",
    value.systemPrompt ?? "",
  ]);
}

function isProfileValueEqual(a: AgentProfileValue, b: AgentProfileValue): boolean {
  return (
    normalizeComparableProfileValue(a) === normalizeComparableProfileValue(b) &&
    shallowEqualFeatureValues(a.featureValues, b.featureValues)
  );
}

export function openAgentProfileForm(snapshot: AgentProfileFormSnapshot): AgentProfileFormModel {
  let entries: readonly ProviderSnapshotEntry[] = snapshot.entries ? [...snapshot.entries] : [];
  let catalogResolution: AgentProfileResolutionStatus = snapshot.entries ? "complete" : "idle";
  let resolvedFeatureKey: string | null = null;
  let resolvedFeatures: AgentFeature[] = [];
  let listeners = new Set<() => void>();
  let closed = false;
  let nameTouchedByUser =
    snapshot.mode === "edit" || Boolean((snapshot.seed?.name ?? snapshot.profile?.name)?.trim());
  let baseline = buildInitialState(snapshot);

  function derive(incoming: AgentProfileFormState): AgentProfileFormState {
    const models = resolveModels(entries, incoming.provider);
    const modes = resolveModes(entries, incoming.provider);
    const next = seedSelections(incoming, {
      entry: findEntry(entries, incoming.provider),
      models,
      modes,
    });
    const thinking = resolveThinkingOptions(entries, next.provider, next.modelId);
    const featureRequest = buildFeatureRequest(next);
    const featureRequestKey = buildFeatureRequestKey(featureRequest);
    const featuresAreCurrent =
      featureRequestKey !== null && featureRequestKey === resolvedFeatureKey;
    const features = featuresAreCurrent
      ? applyFeatureValues(resolvedFeatures, next.featureValues)
      : [];
    const featureResolution = resolveFeatureStatus(featureRequestKey, featuresAreCurrent);

    const withOptions: AgentProfileFormState = {
      ...next,
      providerOptions: buildProviderOptions(entries),
      modelOptions: buildModelOptions(models),
      unifiedModelOptions: buildUnifiedModelOptions(entries),
      modeOptions: buildModeOptions(modes),
      thinkingOptions: buildThinkingOptions(thinking),
      features,
      providerDisplay: refineDisplay(
        next.providerDisplay,
        next.provider,
        findEntry(entries, next.provider)?.label ?? null,
      ),
      modelDisplay: refineDisplay(
        next.modelDisplay,
        next.modelId,
        models.find((model) => model.id === next.modelId)?.label ?? null,
      ),
      modeDisplay: refineDisplay(
        next.modeDisplay,
        next.modeId,
        (() => {
          const mode = modes.find((entry) => entry.id === next.modeId);
          return mode ? formatAgentModeLabel(mode) : null;
        })(),
      ),
      thinkingDisplay: refineDisplay(
        next.thinkingDisplay,
        next.thinkingOptionId,
        (() => {
          const option = thinking.find((entry) => entry.id === next.thinkingOptionId);
          return option ? formatThinkingOptionLabel(option) : null;
        })(),
      ),
      catalogResolution,
      featureResolution,
      featureRequest,
      featureRequestKey,
    };

    const disclosure = buildFormDisclosure(
      withOptions,
      models.length,
      modes.length,
      thinking.length,
      features.length,
    );
    const canSubmit =
      withOptions.name.trim().length > 0 &&
      withOptions.provider.length > 0 &&
      !withOptions.isSubmitting;
    const resolved: AgentProfileFormState = { ...withOptions, disclosure, canSubmit };
    const draft = draftValue(resolved, models);
    const submitValue = canSubmit ? draft : null;
    const baselineModels = resolveModels(entries, baseline.provider);
    const isDirty = !isProfileValueEqual(draft, draftValue(baseline, baselineModels));
    return { ...resolved, isDirty, submitValue };
  }

  function hydrateBaseline() {
    baseline = seedSelections(baseline, {
      entry: findEntry(entries, baseline.provider),
      models: resolveModels(entries, baseline.provider),
      modes: resolveModes(entries, baseline.provider),
    });
  }

  hydrateBaseline();
  let state = derive(baseline);

  function publish(
    mutate: (current: AgentProfileFormState) => AgentProfileFormState,
    options?: { userEdit?: boolean },
  ): void {
    if (closed) {
      return;
    }
    const mutated = mutate(state);
    const nextRevision =
      options?.userEdit && mutated !== state ? state.draftRevision + 1 : state.draftRevision;
    state = derive(
      nextRevision === mutated.draftRevision
        ? mutated
        : { ...mutated, draftRevision: nextRevision },
    );
    for (const listener of listeners) {
      listener();
    }
  }

  return {
    getState: () => state,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    close: () => {
      closed = true;
      listeners = new Set();
    },
    applyProviderCatalog: (nextEntries) => {
      entries = [...nextEntries];
      catalogResolution = "complete";
      hydrateBaseline();
      publish((current) => current);
    },
    applyFeatures: (requestKey, features) => {
      if (requestKey !== state.featureRequestKey) {
        return;
      }
      resolvedFeatureKey = requestKey;
      resolvedFeatures = [...features];
      const drawnFeatureIds = new Set([
        ...state.drawnFeatureIds,
        ...features.map((feature) => feature.id),
      ]);
      if (requestKey === buildFeatureRequestKey(buildFeatureRequest(baseline))) {
        baseline = {
          ...baseline,
          drawnFeatureIds,
          availableFeatures: resolvedFeatures,
          featureValues: withLegacyUltracode(
            baseline.featureValues,
            resolvedFeatures,
            baseline.thinkingOptionId,
          ),
        };
      }
      publish((current) => ({
        ...current,
        drawnFeatureIds,
        availableFeatures: resolvedFeatures,
        featureValues: withLegacyUltracode(
          current.featureValues,
          resolvedFeatures,
          current.thinkingOptionId,
        ),
      }));
    },
    applyFeaturesUnavailable: (requestKey) => {
      if (requestKey !== state.featureRequestKey) {
        return;
      }
      resolvedFeatureKey = requestKey;
      resolvedFeatures = [];
      publish((current) => current);
    },
    setName: (value) => {
      nameTouchedByUser = value.trim().length > 0;
      publish((current) => ({ ...current, name: value }), { userEdit: true });
    },
    setAppearance: (value) =>
      publish((current) => ({ ...current, icon: value.icon, color: value.color }), {
        userEdit: true,
      }),
    setNotes: (value) => publish((current) => ({ ...current, notes: value }), { userEdit: true }),
    setSystemPrompt: (value) =>
      publish((current) => ({ ...current, systemPrompt: value }), { userEdit: true }),
    setProvider: (providerId, display) =>
      publish(
        (current) => {
          if (current.provider === providerId) {
            return current;
          }
          return {
            ...current,
            provider: providerId,
            providerDisplay: display,
            modelId: "",
            modelDisplay: null,
            modeId: "",
            modeDisplay: null,
            thinkingOptionId: "",
            thinkingDisplay: null,
            featureValues: {},
            drawnFeatureIds: new Set(),
            availableFeatures: [],
          };
        },
        { userEdit: true },
      ),
    setModel: (modelId, display) =>
      publish(
        (current) => {
          if (current.modelId === modelId) {
            return current;
          }
          const nextThinking = resolveThinkingOptions(entries, current.provider, modelId);
          const keepsThinking =
            current.thinkingOptionId.length > 0 &&
            nextThinking.some((option) => option.id === current.thinkingOptionId);
          return {
            ...current,
            modelId,
            modelDisplay: display,
            thinkingOptionId: keepsThinking ? current.thinkingOptionId : "",
            thinkingDisplay: keepsThinking ? current.thinkingDisplay : null,
          };
        },
        { userEdit: true },
      ),
    setProviderModel: (providerId, modelId, display) =>
      publish(
        (current) =>
          applyProviderModelSelection(
            current,
            entries,
            providerId,
            modelId,
            display,
            nameTouchedByUser,
          ),
        { userEdit: true },
      ),
    setMode: (modeId, display) =>
      publish((current) => ({ ...current, modeId, modeDisplay: display }), { userEdit: true }),
    setThinking: (thinkingOptionId, display) =>
      publish((current) => ({ ...current, thinkingOptionId, thinkingDisplay: display }), {
        userEdit: true,
      }),
    setTier: (tier) =>
      publish((current) => (current.tier === tier ? current : { ...current, tier }), {
        userEdit: true,
      }),
    setFeatureValue: (featureId, value) =>
      publish(
        (current) => ({
          ...current,
          featureValues: { ...current.featureValues, [featureId]: value },
        }),
        { userEdit: true },
      ),
    setSubmitting: (value) => publish((current) => ({ ...current, isSubmitting: value })),
    setSubmitError: (value) => publish((current) => ({ ...current, submitError: value })),
  };
}
