import { describe, expect, it } from "vitest";
import { openDraftFeatures } from "./draft-features-model";

const FAST = { type: "toggle" as const, id: "fast_mode", label: "Fast", value: false };

describe("draft feature ownership", () => {
  it("temporarily drops previously drawn controls, not opaque options, and restores user edits", () => {
    const model = openDraftFeatures({
      provider: "claude",
      seed: { sandbox_mode: "read-only", fast_mode: false },
    });
    model.requestFeatures("opus");
    model.applyFeatures("opus", [FAST]);
    model.setFeatureValue("fast_mode", true);
    model.requestFeatures("haiku");
    model.applyFeatures("haiku", []);
    expect(model.getState().values).toEqual({ sandbox_mode: "read-only" });
    model.requestFeatures("opus-again");
    model.applyFeatures("opus-again", [FAST]);
    expect(model.getState().values).toEqual({ sandbox_mode: "read-only", fast_mode: true });
  });

  it("keeps remembered < seed < edits precedence and reset returns to the native default", () => {
    const model = openDraftFeatures({ provider: "claude", seed: { fast_mode: false } });
    model.setRemembered("claude", { fast_mode: true, retired: true });
    model.requestFeatures("opus");
    model.applyFeatures("opus", [FAST]);
    expect(model.getState().values).toEqual({ fast_mode: false });
    model.setFeatureValue("fast_mode", true);
    expect(model.getState().values).toEqual({ fast_mode: true });
    model.setFeatureValue("fast_mode", null);
    expect(model.getState().values).toEqual({});
    expect(model.getState().features).toEqual([FAST]);
  });

  it("ignores stale model responses and remembered values for another Provider", () => {
    const model = openDraftFeatures({ provider: "claude" });
    model.requestFeatures("old-model");
    model.requestFeatures("new-model");
    model.applyFeatures("old-model", [FAST]);
    expect(model.getState().features).toEqual([]);
    model.setRemembered("codex", { fast_mode: true });
    model.applyFeatures("new-model", [FAST]);
    expect(model.getState().values).toEqual({});
    model.observeProvider("codex");
    model.applyFeatures("new-model", [FAST]);
    expect(model.getState().features).toEqual([]);
  });

  it("retains legacy Ultracode only when an independent control is advertised", () => {
    const model = openDraftFeatures({ provider: "claude" });
    model.applyProfile({ provider: "claude", featureValues: {}, thinkingOptionId: "ultracode" });
    model.requestFeatures("old-host");
    model.applyFeatures("old-host", []);
    expect(model.getState().values).toEqual({});
    model.requestFeatures("new-host");
    model.applyFeatures("new-host", [
      { type: "toggle", id: "ultracode", label: "Ultracode", value: false },
    ]);
    expect(model.getState().values).toEqual({ ultracode: true });
    model.setFeatureValue("ultracode", null);
    model.applyFeatures("new-host", [
      { type: "toggle", id: "ultracode", label: "Ultracode", value: false },
    ]);
    expect(model.getState().values).toEqual({});
  });

  it("preserves native defaults without making them explicit and resolves a seeded tier alias", () => {
    const speed = {
      type: "select" as const,
      id: "service_tier",
      label: "Speed",
      value: "priority",
      options: [
        { id: "default", label: "Normal" },
        { id: "priority", label: "Fast" },
      ],
    };
    const model = openDraftFeatures({ provider: "codex" });
    model.requestFeatures("codex");
    model.applyFeatures("codex", [speed]);
    expect(model.getState().values).toEqual({});
    expect(model.getState().features).toEqual([speed]);
    model.applyProfile({
      provider: "codex",
      featureValues: { service_tier: "fast", sandbox_mode: "read-only" },
    });
    expect(model.getState().values).toEqual({
      service_tier: "priority",
      sandbox_mode: "read-only",
    });
    model.setFeatureValue("service_tier", null);
    expect(model.getState().values).toEqual({ sandbox_mode: "read-only" });
    expect(model.getState().features).toEqual([speed]);
  });

  it("offers and sends Flex only with an advertised tier control, then restores the saved choice", () => {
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
    const model = openDraftFeatures({ provider: "codex", seed: { service_tier: "flex" } });
    model.requestFeatures("with-flex");
    model.applyFeatures("with-flex", [speed]);
    expect(model.getState().values).toEqual({ service_tier: "flex" });
    expect(model.getState().features).toEqual([{ ...speed, value: "flex" }]);
    model.requestFeatures("without-flex");
    model.applyFeatures("without-flex", [
      { ...speed, options: [{ id: "default", label: "Normal" }] },
    ]);
    expect(model.getState().values).toEqual({});
    expect(model.getState().features).toEqual([
      { ...speed, value: "default", options: [{ id: "default", label: "Normal" }] },
    ]);
    model.requestFeatures("restored-flex");
    model.applyFeatures("restored-flex", [speed]);
    expect(model.getState().values).toEqual({ service_tier: "flex" });
  });

  it("retains a seed during initial Provider discovery and restores only valid remembered controls", () => {
    const model = openDraftFeatures({ provider: null, seed: { sandbox_mode: "read-only" } });
    model.observeProvider("claude");
    model.setRemembered("claude", { fast_mode: true, retired_flag: true });
    expect(model.getState().values).toEqual({ sandbox_mode: "read-only" });
    model.requestFeatures("claude");
    model.applyFeatures("claude", [FAST]);
    expect(model.getState().values).toEqual({ sandbox_mode: "read-only", fast_mode: true });
  });

  it("applies another Provider's profile atomically but clears manual switches", () => {
    const model = openDraftFeatures({ provider: "claude", seed: { fast_mode: true } });
    const observed: unknown[] = [];
    model.subscribe(() =>
      observed.push({ provider: model.getState().provider, values: model.getState().values }),
    );
    model.applyProfile({ provider: "codex", featureValues: { sandbox_mode: "read-only" } });
    expect(observed).toEqual([{ provider: "codex", values: { sandbox_mode: "read-only" } }]);
    model.observeProvider("codex");
    expect(model.getState().values).toEqual({ sandbox_mode: "read-only" });
    model.observeProvider("pi");
    expect(model.getState().values).toEqual({});
  });
});
