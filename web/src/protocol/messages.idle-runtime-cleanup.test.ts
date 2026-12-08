import { describe, expect, it } from "vitest";
import { MutableDaemonConfigPatchSchema, MutableDaemonConfigSchema } from "./messages.js";

const baseConfig = {
  providers: {},
  metadataGeneration: { providers: [] },
};

describe("idle runtime cleanup daemon setting", () => {
  it("accepts the flat boolean key in the daemon config view and in a patch", () => {
    const parsed = MutableDaemonConfigSchema.parse({
      ...baseConfig,
      idleRuntimeCleanup: false,
    });
    const patch = MutableDaemonConfigPatchSchema.parse({ idleRuntimeCleanup: true });

    // Declared keys, not unknown passthrough keys: the settings card reads and writes them by name.
    const fromConfig: boolean | undefined = parsed.idleRuntimeCleanup;
    const fromPatch: boolean | undefined = patch.idleRuntimeCleanup;

    expect(fromConfig).toBe(false);
    expect(fromPatch).toBe(true);
  });

  it("leaves the key undefined when the daemon does not send it", () => {
    const parsed = MutableDaemonConfigSchema.parse(baseConfig);
    const patch = MutableDaemonConfigPatchSchema.parse({});

    expect(parsed.idleRuntimeCleanup).toBeUndefined();
    expect(patch.idleRuntimeCleanup).toBeUndefined();
  });

  it("rejects a value that is not a boolean", () => {
    expect(
      MutableDaemonConfigSchema.safeParse({ ...baseConfig, idleRuntimeCleanup: "yes" }).success,
    ).toBe(false);
    expect(
      MutableDaemonConfigSchema.safeParse({ ...baseConfig, idleRuntimeCleanup: null }).success,
    ).toBe(false);
    expect(MutableDaemonConfigPatchSchema.safeParse({ idleRuntimeCleanup: 1 }).success).toBe(false);
  });
});
