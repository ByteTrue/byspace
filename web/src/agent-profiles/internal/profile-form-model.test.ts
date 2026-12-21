import type { ProviderSnapshotEntry } from "@/protocol/agent-types";
import { describe, expect, it } from "vitest";
import {
  buildFeatureRequestKey,
  openAgentProfileForm,
  type AgentProfileFormModel,
} from "./profile-form-model";

const CLAUDE: ProviderSnapshotEntry = {
  provider: "claude",
  status: "ready",
  enabled: true,
  label: "Claude Code",
  defaultModeId: "plan",
  modes: [
    { id: "plan", label: "Plan" },
    { id: "accept-edits", label: "Accept edits" },
  ],
  models: [
    {
      provider: "claude",
      id: "claude-opus-5",
      label: "Opus 5",
      isDefault: true,
      thinkingOptions: [
        { id: "think", label: "Think" },
        { id: "think-hard", label: "Think hard" },
      ],
    },
    {
      provider: "claude",
      id: "claude-haiku-4-5",
      label: "Haiku 4.5",
      thinkingOptions: [{ id: "think", label: "Think" }],
    },
  ],
};

const CODEX: ProviderSnapshotEntry = {
  provider: "codex",
  status: "ready",
  enabled: true,
  label: "Codex",
  modes: [{ id: "read-only", label: "Read only" }],
  models: [{ provider: "codex", id: "gpt-5.2-codex", label: "GPT-5.2 Codex", isDefault: true }],
};

const DISABLED: ProviderSnapshotEntry = {
  provider: "pi",
  status: "ready",
  enabled: false,
  label: "Pi",
};

const ENTRIES = [CLAUDE, CODEX, DISABLED];

function openWithCatalog(
  snapshot: Parameters<typeof openAgentProfileForm>[0],
): AgentProfileFormModel {
  const model = openAgentProfileForm(snapshot);
  model.applyProviderCatalog(ENTRIES);
  return model;
}

function selectClaude(model: AgentProfileFormModel): void {
  model.setProvider("claude", { label: "Claude Code" });
}

function optionValues(options: readonly { value: string }[]): string[] {
  return options.map((option) => option.value);
}

describe("openAgentProfileForm", () => {
  it("starts a create form empty and cannot submit", () => {
    const model = openWithCatalog({ mode: "create" });
    const state = model.getState();

    expect(state.name).toBe("");
    expect(state.provider).toBe("");
    expect(state.canSubmit).toBe(false);
    expect(state.submitValue).toBeNull();
    expect(state.disclosure.showModelField).toBe(false);
  });

  it("seeds create mode from a model seed before the catalog lands", () => {
    const model = openAgentProfileForm({
      mode: "create",
      seed: { provider: "claude", modelId: "claude-opus-5", name: "Opus 5" },
    });
    const state = model.getState();

    expect(state.name).toBe("Opus 5");
    expect(state.provider).toBe("claude");
    expect(state.modelId).toBe("claude-opus-5");
    expect(state.providerDisplay).toEqual({ label: "claude" });
    expect(state.modelDisplay).toEqual({ label: "claude-opus-5" });
    expect(state.catalogResolution).toBe("idle");
  });

  it("upgrades a seeded model to catalog labels without touching the selection", () => {
    const model = openAgentProfileForm({
      mode: "create",
      seed: { provider: "claude", modelId: "claude-opus-5", name: "Opus 5" },
    });
    model.applyProviderCatalog(ENTRIES);
    const state = model.getState();

    expect(state.providerDisplay).toEqual({ label: "Claude Code" });
    expect(state.modelDisplay).toEqual({ label: "Opus 5" });
    expect(state.modelId).toBe("claude-opus-5");
    expect(state.canSubmit).toBe(true);
    expect(state.submitValue).toMatchObject({
      name: "Opus 5",
      provider: "claude",
      model: "claude-opus-5",
    });
  });

  it("ignores the seed in edit mode", () => {
    const model = openAgentProfileForm({
      mode: "edit",
      profile: { id: "p1", name: "UI work", provider: "claude", model: "claude-haiku-4-5" },
      seed: { provider: "codex", modelId: "gpt-5.2-codex", name: "Nope" },
    });
    const state = model.getState();

    expect(state.name).toBe("UI work");
    expect(state.provider).toBe("claude");
    expect(state.modelId).toBe("claude-haiku-4-5");
  });

  it("lists only enabled providers", () => {
    const model = openWithCatalog({ mode: "create" });

    expect(optionValues(model.getState().providerOptions)).toEqual(["claude", "codex"]);
  });

  it("requires a name and a provider before it can submit", () => {
    const model = openWithCatalog({ mode: "create" });

    model.setName("UI work");
    expect(model.getState().canSubmit).toBe(false);

    selectClaude(model);
    expect(model.getState().canSubmit).toBe(true);
    expect(model.getState().submitValue).toMatchObject({ name: "UI work", provider: "claude" });
  });

  it("omits blank text fields from the submitted value but never a selection", () => {
    const model = openWithCatalog({ mode: "create" });
    model.setName("  Cheap grunt  ");
    model.setProvider("codex", { label: "Codex" });
    model.setNotes("   ");

    // Codex declares no thinking options, so that key is genuinely absent —
    // model and mode are seeded, never left for the host to decide.
    expect(model.getState().submitValue).toEqual({
      name: "Cheap grunt",
      provider: "codex",
      model: "gpt-5.2-codex",
      modeId: "read-only",
      tier: "standard",
    });
  });

  describe("tier", () => {
    it("defaults tier to standard in create and edit mode when omitted", () => {
      const created = openWithCatalog({ mode: "create" });
      expect(created.getState().tier).toBe("standard");

      const edited = openAgentProfileForm({
        mode: "edit",
        profile: { id: "p1", name: "Default", provider: "claude" },
      });
      expect(edited.getState().tier).toBe("standard");
      expect(edited.getState().submitValue?.tier).toBe("standard");
    });

    it("seeds tier from an existing profile and updates submitValue on change", () => {
      const model = openAgentProfileForm({
        mode: "edit",
        profile: { id: "p1", name: "Reviewer", provider: "claude", tier: "strong" },
      });
      expect(model.getState().tier).toBe("strong");
      expect(model.getState().submitValue?.tier).toBe("strong");

      model.setTier("fast");
      expect(model.getState().tier).toBe("fast");
      expect(model.getState().submitValue?.tier).toBe("fast");
    });
  });

  it("seeds edit mode from the stored profile before the catalog lands", () => {
    const model = openAgentProfileForm({
      mode: "edit",
      profile: {
        id: "p1",
        name: "UI work",
        icon: "palette",
        provider: "claude",
        model: "claude-opus-5",
        modeId: "plan",
        thinkingOptionId: "think-hard",
        featureValues: { webSearch: true },
        notes: "Visual work only.",
      },
    });
    const state = model.getState();

    expect(state.name).toBe("UI work");
    expect(state.icon).toBe("palette");
    // Ids double as labels until the catalog arrives.
    expect(state.modelDisplay).toEqual({ label: "claude-opus-5" });
    expect(state.thinkingDisplay).toEqual({ label: "think-hard" });
    expect(state.catalogResolution).toBe("idle");
  });

  it("upgrades seeded displays to catalog labels without touching selections", () => {
    const model = openAgentProfileForm({
      mode: "edit",
      profile: {
        id: "p1",
        name: "UI work",
        provider: "claude",
        model: "claude-opus-5",
        modeId: "plan",
        thinkingOptionId: "think-hard",
      },
    });
    model.applyProviderCatalog(ENTRIES);
    const state = model.getState();

    expect(state.providerDisplay).toEqual({ label: "Claude Code" });
    expect(state.modelDisplay).toEqual({ label: "Opus 5" });
    expect(state.modeDisplay).toEqual({ label: "Plan" });
    expect(state.thinkingDisplay).toEqual({ label: "Think hard" });
    expect(state.modelId).toBe("claude-opus-5");
    expect(state.catalogResolution).toBe("complete");
  });

  it("keeps a stored value the catalog does not know", () => {
    const model = openAgentProfileForm({
      mode: "edit",
      profile: { id: "p1", name: "Legacy", provider: "claude", model: "claude-retired-3" },
    });
    model.applyProviderCatalog(ENTRIES);

    expect(model.getState().modelId).toBe("claude-retired-3");
    expect(model.getState().modelDisplay).toEqual({ label: "claude-retired-3" });
    expect(model.getState().disclosure.showModelField).toBe(true);
  });

  describe("provider cascade", () => {
    it("reseeds every provider-scoped selection when the provider changes", () => {
      const model = openWithCatalog({ mode: "create" });
      model.setName("Test writer");
      selectClaude(model);
      model.setModel("claude-opus-5", { label: "Opus 5" });
      model.setThinking("think-hard", { label: "Think hard" });
      model.applyFeatures(model.getState().featureRequestKey ?? "", [
        { type: "toggle", id: "webSearch", label: "Web search", value: false },
      ]);
      model.setFeatureValue("webSearch", true);

      model.setProvider("codex", { label: "Codex" });
      const state = model.getState();

      // Claude's ids mean nothing under Codex, so each field lands on Codex's own default.
      expect(state.modelId).toBe("gpt-5.2-codex");
      expect(state.modelDisplay).toEqual({ label: "GPT-5.2 Codex" });
      expect(state.thinkingOptionId).toBe("");
      expect(state.thinkingDisplay).toBeNull();
      expect(state.featureValues).toEqual({});
      expect(state.features).toEqual([]);
      expect(state.name).toBe("Test writer");
    });

    it("seeds each provider's default mode", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);

      expect(model.getState().modeId).toBe("plan");

      // Codex declares no defaultModeId, so the first mode it offers stands in.
      model.setProvider("codex", { label: "Codex" });
      expect(model.getState().modeId).toBe("read-only");
    });

    it("re-populates model, mode and thinking options from the new provider", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);

      expect(optionValues(model.getState().modelOptions)).toEqual([
        "claude-opus-5",
        "claude-haiku-4-5",
      ]);
      expect(optionValues(model.getState().thinkingOptions)).toEqual(["think", "think-hard"]);

      model.setProvider("codex", { label: "Codex" });

      expect(optionValues(model.getState().modelOptions)).toEqual(["gpt-5.2-codex"]);
      expect(optionValues(model.getState().modeOptions)).toEqual(["read-only"]);
      // GPT-5.2 Codex declares no thinking options, so the field disappears.
      expect(model.getState().thinkingOptions).toEqual([]);
      expect(model.getState().disclosure.showThinkingField).toBe(false);
    });

    it("ignores a no-op provider selection", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);
      model.setModel("claude-opus-5", { label: "Opus 5" });

      selectClaude(model);

      expect(model.getState().modelId).toBe("claude-opus-5");
    });
  });

  describe("model cascade", () => {
    it("reseeds a thinking level the new model does not offer", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);
      model.setModel("claude-opus-5", { label: "Opus 5" });
      model.setThinking("think-hard", { label: "Think hard" });

      // Haiku offers only "think", so "think-hard" cannot survive the switch.
      model.setModel("claude-haiku-4-5", { label: "Haiku 4.5" });

      expect(model.getState().thinkingOptionId).toBe("think");
      expect(model.getState().thinkingDisplay).toEqual({ label: "Think" });
    });

    it("keeps a thinking level the new model still offers", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);
      model.setModel("claude-opus-5", { label: "Opus 5" });
      model.setThinking("think", { label: "Think" });

      model.setModel("claude-haiku-4-5", { label: "Haiku 4.5" });

      expect(model.getState().thinkingOptionId).toBe("think");
    });

    it("seeds the provider's default model and reads thinking options from it", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);

      expect(model.getState().modelId).toBe("claude-opus-5");
      expect(optionValues(model.getState().thinkingOptions)).toEqual(["think", "think-hard"]);
      expect(model.getState().thinkingOptionId).toBe("think");
    });

    it("offers no way to unset a selection", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);
      const state = model.getState();

      const everyOption = [...state.modelOptions, ...state.modeOptions, ...state.thinkingOptions];

      expect(everyOption.length).toBeGreaterThan(0);
      expect(optionValues(everyOption)).not.toContain("");
    });
  });

  describe("features", () => {
    it.each([
      ["Off", false],
      ["reset", null],
      ["On", true],
    ] as const)(
      "saves %s from a legacy Ultracode profile separately from its effort",
      (_label, value) => {
        const model = openAgentProfileForm({
          mode: "edit",
          profile: {
            id: "legacy-ultracode",
            name: "Legacy Ultracode",
            provider: "claude",
            model: "claude-opus-5-5",
            thinkingOptionId: "ultracode",
          },
          entries: [
            {
              ...CLAUDE,
              models: [
                {
                  provider: "claude",
                  id: "claude-opus-5-5",
                  label: "Opus 5.5",
                  defaultThinkingOptionId: "medium",
                  thinkingOptions: [
                    { id: "medium", label: "Medium" },
                    {
                      id: "xhigh",
                      label: "Extra high",
                      metadata: { replacesThinkingOptionId: "ultracode" },
                    },
                  ],
                },
              ],
            },
          ],
        });
        expect(model.getState().submitValue?.thinkingOptionId).toBe("ultracode");
        model.applyFeatures(model.getState().featureRequestKey ?? "", [
          { type: "toggle", id: "ultracode", label: "Ultracode", value: false },
        ]);
        expect(model.getState().submitValue?.featureValues).toEqual({ ultracode: true });
        model.setFeatureValue("ultracode", value);
        model.applyFeatures(model.getState().featureRequestKey ?? "", [
          { type: "toggle", id: "ultracode", label: "Ultracode", value: false },
        ]);
        const saved = model.getState().submitValue;
        expect(saved?.thinkingOptionId).toBe("xhigh");
        expect(saved?.featureValues).toEqual(value === null ? undefined : { ultracode: value });
      },
    );
    it("asks for features per provider/model/mode/thinking combination", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);

      expect(model.getState().featureRequest).toEqual({
        provider: "claude",
        model: "claude-opus-5",
        modeId: "plan",
        thinkingOptionId: "think",
      });
      const firstKey = model.getState().featureRequestKey;

      model.setModel("claude-haiku-4-5", { label: "Haiku 4.5" });

      expect(model.getState().featureRequestKey).not.toBe(firstKey);
      expect(model.getState().featureRequest).toEqual({
        provider: "claude",
        model: "claude-haiku-4-5",
        modeId: "plan",
        thinkingOptionId: "think",
      });
    });

    it("moves from pending to complete only for the current request", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);
      const key = model.getState().featureRequestKey ?? "";
      expect(model.getState().featureResolution).toBe("pending");

      model.applyFeatures("stale-key", [
        { type: "toggle", id: "webSearch", label: "Web search", value: false },
      ]);
      expect(model.getState().featureResolution).toBe("pending");
      expect(model.getState().features).toEqual([]);

      model.applyFeatures(key, [
        { type: "toggle", id: "webSearch", label: "Web search", value: false },
      ]);
      expect(model.getState().featureResolution).toBe("complete");
      expect(model.getState().disclosure.showFeaturesField).toBe(true);
    });

    it("reflects a set feature value back into the rendered feature", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);
      model.applyFeatures(model.getState().featureRequestKey ?? "", [
        { type: "toggle", id: "webSearch", label: "Web search", value: false },
      ]);

      model.setFeatureValue("webSearch", true);

      expect(model.getState().features[0]).toMatchObject({ id: "webSearch", value: true });
      expect(model.getState().featureValues).toEqual({ webSearch: true });
    });

    it("keeps stored feature values while the feature list is still pending", () => {
      const model = openAgentProfileForm({
        mode: "edit",
        profile: {
          id: "p1",
          name: "UI work",
          provider: "claude",
          featureValues: { webSearch: true },
        },
      });
      model.applyProviderCatalog(ENTRIES);

      expect(model.getState().featureResolution).toBe("pending");
      expect(model.getState().submitValue?.featureValues).toEqual({ webSearch: true });
    });

    it("preserves stored options that have never had a UI control", () => {
      const model = openAgentProfileForm({
        mode: "edit",
        profile: {
          id: "p1",
          name: "UI work",
          provider: "claude",
          featureValues: { webSearch: true, retiredFlag: true },
        },
      });
      model.applyProviderCatalog(ENTRIES);
      model.applyFeatures(model.getState().featureRequestKey ?? "", [
        { type: "toggle", id: "webSearch", label: "Web search", value: false },
      ]);

      expect(model.getState().submitValue?.featureValues).toEqual({
        webSearch: true,
        retiredFlag: true,
      });
    });

    it("omits lost controls from saves without destroying edits when they return", () => {
      const model = openWithCatalog({
        mode: "edit",
        profile: {
          id: "p1",
          name: "UI work",
          provider: "claude",
          featureValues: { sandbox_mode: "read-only", webSearch: true },
        },
      });
      const webSearch = {
        type: "toggle" as const,
        id: "webSearch",
        label: "Web search",
        value: false,
      };
      model.applyFeatures(model.getState().featureRequestKey ?? "", [webSearch]);
      model.setModel("claude-haiku-4-5", { label: "Haiku" });
      model.applyFeatures(model.getState().featureRequestKey ?? "", []);
      expect(model.getState().submitValue?.featureValues).toEqual({ sandbox_mode: "read-only" });
      model.setModel("claude-opus-5", { label: "Opus" });
      model.applyFeatures(model.getState().featureRequestKey ?? "", [webSearch]);
      expect(model.getState().submitValue?.featureValues).toEqual({
        sandbox_mode: "read-only",
        webSearch: true,
      });
    });

    it("keeps Flex selectable and saved only while the profile model advertises it", () => {
      const model = openWithCatalog({
        mode: "edit",
        profile: {
          id: "flex",
          name: "Flex",
          provider: "codex",
          model: "gpt-5.2-codex",
          featureValues: { service_tier: "flex" },
        },
      });
      const speed = {
        type: "select" as const,
        id: "service_tier",
        label: "Speed",
        value: "default",
        options: [
          { id: "default", label: "Normal" },
          { id: "flex", label: "Flex" },
        ],
      };
      const key = model.getState().featureRequestKey ?? "";
      model.applyFeatures(key, [speed]);
      expect(model.getState().features).toEqual([{ ...speed, value: "flex" }]);
      expect(model.getState().submitValue?.featureValues).toEqual({ service_tier: "flex" });
      model.applyFeatures(key, [{ ...speed, options: [{ id: "default", label: "Normal" }] }]);
      expect(model.getState().submitValue?.featureValues).toBeUndefined();
      expect(model.getState().features).toEqual([
        { ...speed, options: [{ id: "default", label: "Normal" }] },
      ]);
      model.applyFeatures(key, [speed]);
      expect(model.getState().submitValue?.featureValues).toEqual({ service_tier: "flex" });
    });

    it("resolves an unavailable feature listing without showing the field", () => {
      const model = openWithCatalog({ mode: "create" });
      selectClaude(model);

      model.applyFeaturesUnavailable(model.getState().featureRequestKey ?? "");

      expect(model.getState().featureResolution).toBe("complete");
      expect(model.getState().disclosure.showFeaturesField).toBe(false);
    });
  });

  it("blocks submission while a save is in flight", () => {
    const model = openWithCatalog({ mode: "create" });
    model.setName("UI work");
    selectClaude(model);

    model.setSubmitting(true);
    expect(model.getState().canSubmit).toBe(false);

    model.setSubmitting(false);
    expect(model.getState().canSubmit).toBe(true);
  });

  it("stops publishing after close", () => {
    const model = openWithCatalog({ mode: "create" });
    let notifications = 0;
    model.subscribe(() => {
      notifications += 1;
    });

    model.setName("a");
    expect(notifications).toBe(1);

    model.close();
    model.setName("b");
    expect(notifications).toBe(1);
    expect(model.getState().name).toBe("a");
  });
});

describe("buildFeatureRequestKey", () => {
  it("is null without a provider", () => {
    expect(buildFeatureRequestKey(null)).toBeNull();
  });

  it("separates the fields so a value cannot bleed across positions", () => {
    expect(buildFeatureRequestKey({ provider: "claude", model: "a|b" })).toBe("claude|a|b||");
    expect(buildFeatureRequestKey({ provider: "claude", modeId: "a" })).not.toBe(
      buildFeatureRequestKey({ provider: "claude", model: "a" }),
    );
  });
});
