import type { AgentFeature } from "@/protocol/agent-types";
import {
  applyFeatureValues,
  resolveFeatureValues,
  resolveOwnedFeatureValues,
  withLegacyUltracode,
  withoutLostFeatureValues,
} from "@/agent-profiles/feature-preferences";

interface DraftFeaturesState {
  provider: string | null;
  legacyThinkingOptionId: string | null;
  seed: Record<string, unknown>;
  remembered: Record<string, unknown>;
  edits: Record<string, unknown>;
  // Only previously drawn keys disappear with a control; opaque launch options survive.
  drawn: ReadonlySet<string>;
  requestKey: string | null;
  available: AgentFeature[];
  features: AgentFeature[];
  values: Record<string, unknown>;
}

interface DraftFeatureProfile {
  provider: string;
  featureValues: Record<string, unknown>;
  thinkingOptionId?: string;
}

/** One draft owns remembered < seed < edit layers; a null edit restores the native default. */
export function openDraftFeatures(input: {
  provider: string | null;
  seed?: Record<string, unknown>;
  initialThinkingOptionId?: string | null;
}) {
  let state: DraftFeaturesState = {
    provider: input.provider,
    legacyThinkingOptionId: input.initialThinkingOptionId ?? null,
    seed: input.seed ?? {},
    remembered: {},
    edits: {},
    drawn: new Set(),
    requestKey: null,
    available: [],
    features: [],
    values: input.seed ?? {},
  };
  const listeners = new Set<() => void>();

  function publish(incoming: DraftFeaturesState) {
    const explicit = { ...incoming.seed, ...incoming.edits };
    const retained = withLegacyUltracode(
      explicit,
      incoming.available,
      incoming.legacyThinkingOptionId,
    );
    const seed = retained === explicit ? incoming.seed : { ...incoming.seed, ultracode: true };
    const next = { ...incoming, seed };
    const remembered = resolveFeatureValues({
      features: next.available,
      persistedFeatureValues: next.remembered,
      localFeatureValues: {},
    });
    const own = withoutLostFeatureValues(
      { ...remembered, ...next.seed, ...next.edits },
      next.drawn,
      next.available,
    );
    const values = resolveOwnedFeatureValues(own, next.available);
    state = { ...next, values, features: applyFeatureValues(next.available, values) };
    for (const listener of listeners) listener();
  }

  function observeProvider(provider: string | null) {
    if (provider === state.provider) return;
    publish({
      ...state,
      provider,
      legacyThinkingOptionId: state.provider === null ? state.legacyThinkingOptionId : null,
      seed: state.provider === null ? state.seed : {},
      remembered: {},
      edits: {},
      drawn: new Set(),
      available: [],
      features: [],
      values: state.provider === null ? state.seed : {},
      requestKey: null,
    });
  }

  publish(state);

  return {
    getState: () => state,
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    observeProvider,
    setRemembered(provider: string | null, remembered: Record<string, unknown>) {
      if (provider !== state.provider || remembered === state.remembered) return;
      publish({ ...state, remembered });
    },
    requestFeatures(requestKey: string) {
      if (requestKey !== state.requestKey) publish({ ...state, requestKey });
    },
    applyFeatures(requestKey: string, available: AgentFeature[]) {
      if (requestKey !== state.requestKey) return;
      const drawn = new Set([...state.drawn, ...available.map((feature) => feature.id)]);
      publish({ ...state, available, drawn });
    },
    setFeatureValue(id: string, value: unknown) {
      publish({ ...state, edits: { ...state.edits, [id]: value } });
    },
    applyProfile({ provider, featureValues: seed, thinkingOptionId }: DraftFeatureProfile) {
      const sameProvider = provider === state.provider;
      publish({
        ...state,
        provider,
        seed,
        edits: {},
        legacyThinkingOptionId: thinkingOptionId ?? null,
        remembered: sameProvider ? state.remembered : {},
        drawn: sameProvider ? state.drawn : new Set(),
        available: sameProvider ? state.available : [],
        requestKey: sameProvider ? state.requestKey : null,
      });
    },
  };
}
