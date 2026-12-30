import { describe, expect, it } from "vitest";
import { MutableDaemonConfigPatchSchema, MutableDaemonConfigSchema } from "./messages.js";

const baseConfig = {
  relayEndpoints: [],
  providers: {},
  metadataGeneration: { providers: [] },
  idleRuntimeCleanup: true,
  resumeOnStartup: false,
  resumePrompt: "Resume working.",
  update: { autoCheck: true, autoDownload: true, idleAutoRestart: true, checkIntervalMinutes: 360 },
  keepAwake: "system",
  startAtLogin: true,
};

describe("idle runtime cleanup daemon setting", () => {
  it("accepts the flat boolean key in the daemon config view and in a patch", () => {
    const parsed = MutableDaemonConfigSchema.parse({
      ...baseConfig,
      idleRuntimeCleanup: false,
    });
    const patch = MutableDaemonConfigPatchSchema.parse({ idleRuntimeCleanup: true });

    // Declared keys, not unknown passthrough keys: the settings card reads and writes them by name.
    const fromConfig: boolean = parsed.idleRuntimeCleanup;
    const fromPatch: boolean | undefined = patch.idleRuntimeCleanup;

    expect(fromConfig).toBe(false);
    expect(fromPatch).toBe(true);
  });

  it("requires the key in the config view but not in a patch", () => {
    // The daemon always sends it, so a view without the key is malformed. A
    // patch leaves a setting the user did not touch alone.
    const withoutKey = {
      providers: {},
      metadataGeneration: { providers: [] },
      update: baseConfig.update,
      keepAwake: baseConfig.keepAwake,
      startAtLogin: baseConfig.startAtLogin,
    };
    const patch = MutableDaemonConfigPatchSchema.parse({});

    expect(MutableDaemonConfigSchema.safeParse(baseConfig).success).toBe(true);
    expect(MutableDaemonConfigSchema.safeParse(withoutKey).success).toBe(false);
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
