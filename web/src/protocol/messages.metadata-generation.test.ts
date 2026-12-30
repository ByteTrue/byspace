import { describe, expect, it } from "vitest";
import { MutableDaemonConfigPatchSchema, MutableDaemonConfigSchema } from "./messages.js";
import { normalizeMutableDaemonConfig } from "./normalize.js";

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

describe("metadata generation instructions", () => {
  it("carries host instructions in the config view and in a patch", () => {
    const parsed = normalizeMutableDaemonConfig(
      MutableDaemonConfigSchema.parse({
        ...baseConfig,
        metadataGeneration: {
          providers: [{ provider: "pi", model: "fast" }],
          instructions: "Write in Simplified Chinese.",
        },
      }),
    );
    const patch = MutableDaemonConfigPatchSchema.parse({
      metadataGeneration: { instructions: "Keep commits short." },
    });

    expect(parsed.metadataGeneration.instructions).toBe("Write in Simplified Chinese.");
    expect(patch.metadataGeneration).toEqual({ instructions: "Keep commits short." });
  });

  it("keeps instructions optional while providers stay declared", () => {
    const withoutInstructions = normalizeMutableDaemonConfig(
      MutableDaemonConfigSchema.parse(baseConfig),
    );

    expect(withoutInstructions.metadataGeneration.providers).toEqual([]);
    expect(withoutInstructions.metadataGeneration.instructions).toBeUndefined();
  });

  it("rejects instructions that are not a string", () => {
    expect(
      MutableDaemonConfigSchema.safeParse({
        ...baseConfig,
        metadataGeneration: { providers: [], instructions: 42 },
      }).success,
    ).toBe(false);
    expect(
      MutableDaemonConfigPatchSchema.safeParse({
        metadataGeneration: { instructions: null },
      }).success,
    ).toBe(false);
  });
});
