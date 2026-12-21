import { describe, expect, it } from "vitest";

import { ProviderOverrideSchema } from "./provider-config";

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
