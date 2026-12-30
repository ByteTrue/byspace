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

describe("terminal agent hook provider settings", () => {
  it("accepts partial provider-keyed settings and patches", () => {
    const parsed = MutableDaemonConfigSchema.parse({
      ...baseConfig,
      terminalAgentHooks: { claude: true, pi: false },
    });
    const patch = MutableDaemonConfigPatchSchema.parse({
      terminalAgentHooks: { pi: true },
    });

    expect(parsed.terminalAgentHooks).toEqual({ claude: true, pi: false });
    expect(patch.terminalAgentHooks).toEqual({ pi: true });
  });
});
