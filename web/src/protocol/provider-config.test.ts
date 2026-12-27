import { describe, expect, it } from "vitest";

import { ProviderOverrideSchema, ProviderOverridesSchema } from "./provider-config";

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

describe("provider extends chains", () => {
  it.each(["claude", "codex", "opencode", "pi", "omp", "muse", "agy", "antigravity"])(
    "accepts the supported extends base %s",
    (base) => {
      const parsed = ProviderOverridesSchema.safeParse({
        "my-agent": { extends: base, label: "My Agent" },
      });
      expect(parsed.success).toBe(true);
    },
  );

  it("accepts a configured base, including a chained alias and an ACP preset", () => {
    const parsed = ProviderOverridesSchema.safeParse({
      "team-base": { extends: "claude", label: "Team Base" },
      "team-child": { extends: "team-base", label: "Team Child" },
      copilot: { extends: "acp", label: "Copilot", command: ["copilot", "--acp"] },
      "work-copilot": { extends: "copilot", label: "Work Copilot" },
    });
    expect(parsed.success).toBe(true);
  });

  it("accepts the opt-in native self-overrides written by the provider catalog", () => {
    const parsed = ProviderOverridesSchema.safeParse({
      omp: { extends: "omp", label: "Oh My Pi", command: ["omp", "--mode", "rpc-ui"] },
      muse: { extends: "muse", label: "Muse Code", command: ["muse"] },
    });
    expect(parsed.success).toBe(true);
  });

  it("rejects an unknown extends base", () => {
    const parsed = ProviderOverridesSchema.safeParse({
      "my-agent": { extends: "ghost", label: "My Agent" },
    });
    expect(parsed.success).toBe(false);
  });

  it("rejects cyclic extends chains", () => {
    expect(
      ProviderOverridesSchema.safeParse({
        a: { extends: "b", label: "A" },
        b: { extends: "a", label: "B" },
      }).success,
    ).toBe(false);
    expect(
      ProviderOverridesSchema.safeParse({
        a: { extends: "a", label: "A" },
      }).success,
    ).toBe(false);
  });

  it("rejects extending a disabled optional base but allows a disabled built-in base", () => {
    expect(
      ProviderOverridesSchema.safeParse({
        "work-copilot": { extends: "copilot", label: "Work Copilot" },
        copilot: {
          extends: "acp",
          label: "Copilot",
          command: ["copilot", "--acp"],
          enabled: false,
        },
      }).success,
    ).toBe(false);
    expect(
      ProviderOverridesSchema.safeParse({
        "work-claude": { extends: "claude", label: "Work Claude" },
        claude: { enabled: false },
      }).success,
    ).toBe(true);
  });

  it("rejects a commandless ACP base anywhere in the chain", () => {
    expect(
      ProviderOverridesSchema.safeParse({
        copilot: { extends: "acp", label: "Copilot" },
      }).success,
    ).toBe(false);
    expect(
      ProviderOverridesSchema.safeParse({
        copilot: { extends: "acp", label: "Copilot" },
        "work-copilot": {
          extends: "copilot",
          label: "Work Copilot",
          command: ["copilot", "--acp"],
        },
      }).success,
    ).toBe(false);
  });
});
