import { describe, expect, it } from "vitest";
import { MutableDaemonConfigPatchSchema, MutableDaemonConfigSchema } from "./messages.js";

const baseConfig = {
  relayEndpoints: [],
  providers: {},
  metadataGeneration: { providers: [] },
  idleRuntimeCleanup: true,
  resumeOnStartup: false,
  resumePrompt: "Resume working.",
};

describe("daemon lifecycle settings", () => {
  it("declares the lifecycle settings in the daemon config view and in a patch", () => {
    const parsed = MutableDaemonConfigSchema.parse({
      ...baseConfig,
      update: {
        autoCheck: false,
        autoDownload: true,
        idleAutoRestart: true,
        checkIntervalMinutes: 360,
      },
      keepAwake: "display",
      startAtLogin: false,
    });
    const patch = MutableDaemonConfigPatchSchema.parse({
      update: { autoCheck: true },
      keepAwake: "off",
      startAtLogin: true,
    });
    const always = MutableDaemonConfigPatchSchema.parse({ keepAwake: "always-display" });

    // Declared keys, not unknown passthrough keys: the settings section reads and writes them by
    // name, and a patch leaves the preferences the user did not touch alone.
    expect(parsed.update.checkIntervalMinutes).toBe(360);
    expect(parsed.keepAwake).toBe("display");
    expect(parsed.startAtLogin).toBe(false);
    expect(patch.update).toEqual({ autoCheck: true });
    expect(patch.keepAwake).toBe("off");
    expect(patch.startAtLogin).toBe(true);
    expect(always.keepAwake).toBe("always-display");
  });

  // Start at login is the one registration. The configuration view and a patch carry no second
  // door for installing a service, so no client can ask for a registration the daemon does not own.
  it("carries no second registration door", () => {
    expect(Object.keys(MutableDaemonConfigSchema.shape)).not.toContain("service");
    expect(Object.keys(MutableDaemonConfigPatchSchema.shape)).not.toContain("service");
  });

  it("requires the lifecycle settings: every view the daemon sends reports them", () => {
    expect(MutableDaemonConfigSchema.safeParse(baseConfig).success).toBe(false);
  });

  it("rejects a value the daemon does not act on", () => {
    expect(
      MutableDaemonConfigSchema.safeParse({ ...baseConfig, keepAwake: "sometimes" }).success,
    ).toBe(false);
    expect(MutableDaemonConfigPatchSchema.safeParse({ startAtLogin: "yes" }).success).toBe(false);
    expect(
      MutableDaemonConfigPatchSchema.safeParse({ update: { checkIntervalMinutes: 0 } }).success,
    ).toBe(false);
  });
});
