import { describe, expect, it } from "vitest";
import type { AgentFeature, AgentModelDefinition } from "@/protocol/agent-types";
import {
  buildDraftCommandConfig,
  resolveEffectiveComposerThinkingOptionId,
  type ProviderSelectionState,
} from "@/provider-selection/provider-selection";
import { resolveLegacyUltracodeThinking } from "@/provider-selection/model-catalog";
import { openDraftFeatures } from "./draft-features-model";

const ULTRACODE: AgentFeature = {
  type: "toggle",
  id: "ultracode",
  label: "Ultracode",
  value: false,
};
const MODEL: AgentModelDefinition = {
  provider: "claude",
  id: "claude-opus-5-5",
  label: "Opus 5.5",
  defaultThinkingOptionId: "medium",
  thinkingOptions: [
    { id: "medium", label: "Medium" },
    { id: "high", label: "High" },
    { id: "xhigh", label: "Extra high", metadata: { replacesThinkingOptionId: "ultracode" } },
  ],
};

function draftConfig(input: {
  model?: AgentModelDefinition;
  thinkingOptionId: string;
  features: AgentFeature[];
  featureValues?: Record<string, unknown>;
  edit?: boolean | null;
}) {
  const model = input.model ?? MODEL;
  const draft = openDraftFeatures({ provider: "claude" });
  draft.applyProfile({
    provider: "claude",
    thinkingOptionId: input.thinkingOptionId,
    featureValues: input.featureValues ?? {},
  });
  draft.requestFeatures("current");
  draft.applyFeatures("current", input.features);
  if (input.edit !== undefined) draft.setFeatureValue("ultracode", input.edit);
  // A later catalog response must not resurrect a reset legacy setting.
  draft.applyFeatures("current", input.features);
  const selection: ProviderSelectionState = {
    provider: "claude",
    modelId: model.id,
    modeId: "default",
    thinkingOptionId: input.thinkingOptionId,
    availableModels: [model],
    modeOptions: [],
  };
  return buildDraftCommandConfig({
    selection,
    cwd: "/repo",
    effectiveModelId: model.id,
    effectiveThinkingOptionId: resolveLegacyUltracodeThinking({
      model,
      thinkingOptionId: resolveEffectiveComposerThinkingOptionId(selection, model.id),
      features: draft.getState().features,
    }),
    featureValues: draft.getState().values,
  });
}

describe("Ultracode draft launch payload", () => {
  it.each([
    ["Off", false, { ultracode: false }],
    ["reset", null, {}],
    ["On", true, { ultracode: true }],
  ] as const)("separates legacy effort from %s", (_label, edit, featureValues) => {
    expect(draftConfig({ thinkingOptionId: "ultracode", features: [ULTRACODE], edit })).toEqual({
      provider: "claude",
      model: "claude-opus-5-5",
      cwd: "/repo",
      thinkingOptionId: "xhigh",
      featureValues,
    });
  });

  it("respects a saved Off alongside an older profile's legacy thinking ID", () => {
    expect(
      draftConfig({
        thinkingOptionId: "ultracode",
        features: [ULTRACODE],
        featureValues: { ultracode: false },
      }),
    ).toEqual({
      provider: "claude",
      model: "claude-opus-5-5",
      cwd: "/repo",
      thinkingOptionId: "xhigh",
      featureValues: { ultracode: false },
    });
  });

  it("retains the bundled legacy setting until the independent control is advertised", () => {
    expect(draftConfig({ thinkingOptionId: "ultracode", features: [] })).toEqual({
      provider: "claude",
      model: "claude-opus-5-5",
      cwd: "/repo",
      thinkingOptionId: "ultracode",
      featureValues: {},
    });
  });

  it("preserves an older catalog's legacy choice without inventing an independent toggle", () => {
    const model: AgentModelDefinition = {
      ...MODEL,
      thinkingOptions: [
        { id: "high", label: "High" },
        { id: "ultracode", label: "Ultra Code" },
      ],
    };
    expect(draftConfig({ model, thinkingOptionId: "ultracode", features: [] })).toEqual({
      provider: "claude",
      model: "claude-opus-5-5",
      cwd: "/repo",
      thinkingOptionId: "ultracode",
      featureValues: {},
    });
  });

  it.each(["medium", "high", "xhigh"])(
    "keeps %s independent of the On setting",
    (thinkingOptionId) => {
      expect(draftConfig({ thinkingOptionId, features: [ULTRACODE], edit: true })).toEqual({
        provider: "claude",
        model: "claude-opus-5-5",
        cwd: "/repo",
        thinkingOptionId,
        featureValues: { ultracode: true },
      });
    },
  );

  it("uses the supported effort and no invented toggle on an unsupported model", () => {
    const model: AgentModelDefinition = {
      ...MODEL,
      id: "claude-opus-4-6",
      defaultThinkingOptionId: "high",
      thinkingOptions: [{ id: "high", label: "High" }],
    };
    expect(draftConfig({ model, thinkingOptionId: "ultracode", features: [] })).toEqual({
      provider: "claude",
      model: "claude-opus-4-6",
      cwd: "/repo",
      thinkingOptionId: "high",
      featureValues: {},
    });
  });
});
