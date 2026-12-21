import { describe, expect, it } from "vitest";

import { applyFeatureValues, resolveFeatureValues } from "./feature-preferences";

describe("feature-preferences", () => {
  const features = [
    {
      type: "toggle" as const,
      id: "fast_mode",
      label: "Fast",
      value: false,
    },
    {
      type: "toggle" as const,
      id: "plan_mode",
      label: "Plan",
      value: false,
    },
  ];

  it("resolves Codex's old Fast alias only when the advertised tier exists", () => {
    const speed = {
      type: "select" as const,
      id: "service_tier",
      label: "Speed",
      value: "default",
      options: [
        { id: "default", label: "Normal" },
        { id: "priority", label: "Fast" },
      ],
    };
    expect(applyFeatureValues([speed], { service_tier: "fast" })[0]).toMatchObject({
      value: "priority",
    });
    expect(
      applyFeatureValues([{ ...speed, options: [{ id: "default", label: "Normal" }] }], {
        service_tier: "fast",
      })[0],
    ).toMatchObject({ value: "default" });
    expect(applyFeatureValues([speed], { service_tier: null })[0]).toMatchObject({
      value: "default",
    });
  });

  it("ignores malformed remembered toggles instead of coercing them on", () => {
    expect(
      resolveFeatureValues({
        features,
        persistedFeatureValues: { fast_mode: "false" },
        localFeatureValues: {},
      }),
    ).toEqual({});
  });

  it("restores persisted values for available features", () => {
    expect(
      resolveFeatureValues({
        features,
        persistedFeatureValues: {
          fast_mode: true,
          unknown_feature: true,
        },
        localFeatureValues: {},
      }),
    ).toEqual({
      fast_mode: true,
    });
  });

  it("prefers local values over persisted values", () => {
    expect(
      resolveFeatureValues({
        features,
        persistedFeatureValues: {
          fast_mode: true,
          plan_mode: false,
        },
        localFeatureValues: {
          fast_mode: false,
        },
      }),
    ).toEqual({
      fast_mode: false,
      plan_mode: false,
    });
  });
});
