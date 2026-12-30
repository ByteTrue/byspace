import { describe, expect, it } from "vitest";
import type { MutableDaemonConfig } from "@/protocol/messages";
import { buildIdleRuntimeCleanupPatch, isIdleRuntimeCleanupEnabled } from "./idle-runtime-cleanup";

function configWith(idleRuntimeCleanup: boolean): MutableDaemonConfig {
  return {
    relayEndpoints: [],
    providers: {},
    metadataGeneration: { providers: [] },
    autoArchiveAfterMerge: false,
    idleRuntimeCleanup,
    resumeOnStartup: false,
    resumePrompt: "Resume working.",
    appendSystemPrompt: "",
    update: {
      autoCheck: true,
      autoDownload: true,
      idleAutoRestart: true,
      checkIntervalMinutes: 360,
    },
    keepAwake: "system",
    startAtLogin: true,
  };
}

describe("idle runtime cleanup setting", () => {
  it("reads the daemon value and defaults to on before the config loads", () => {
    expect(isIdleRuntimeCleanupEnabled(null)).toBe(true);
    expect(isIdleRuntimeCleanupEnabled(configWith(true))).toBe(true);
    expect(isIdleRuntimeCleanupEnabled(configWith(false))).toBe(false);
  });

  it("builds a patch that carries only this setting", () => {
    expect(buildIdleRuntimeCleanupPatch(false)).toEqual({ idleRuntimeCleanup: false });
    expect(buildIdleRuntimeCleanupPatch(true)).toEqual({ idleRuntimeCleanup: true });
  });
});
