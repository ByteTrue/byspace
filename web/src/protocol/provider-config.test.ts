import { describe, expect, it } from "vitest";

import { ProviderOverrideSchema } from "./provider-config";

describe("configured native options", () => {
  it("round-trips raw options and legacy params without merging preferences", () => {
    const config = {
      extends: "codex",
      label: "Controlled Codex",
      params: { legacy: true },
      options: { features: { network_proxy: false, multi_agent_v2: null }, native: [] },
    };
    expect(ProviderOverrideSchema.parse(config)).toEqual(config);
  });
});

describe("provider environment configuration", () => {
  it("retains unsetEnv alongside replacement environment values", () => {
    const config = {
      unsetEnv: ["AMBIENT_ONLY", "RESTORE"],
      env: { RESTORE: "fixture-provider" },
    };

    expect(ProviderOverrideSchema.parse(config)).toEqual(config);
  });

  it("rejects non-string unsetEnv entries", () => {
    expect(ProviderOverrideSchema.safeParse({ unsetEnv: [42] }).success).toBe(false);
  });
});
