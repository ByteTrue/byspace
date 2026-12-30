import { describe, expect, it } from "vitest";
import {
  ChiefRuntimeStatusSchema,
  MutableDaemonConfigPatchSchema,
  MutableDaemonConfigSchema,
  SessionOutboundMessageSchema,
} from "./messages.js";
import { WSOutboundMessageSchema as GeneratedWSOutboundMessageSchema } from "./generated/validation/ws-outbound.aot.js";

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

const chiefStatus = {
  workspaceDir: "/home/user/.byspace/chief",
  mainAgentId: "agt_chief_main",
  provider: "pi",
  model: "anthropic/claude-sonnet-4-6",
  thinkingOptionId: "high",
  modeId: "yolo",
  telegram: { configured: false, connected: false },
  heartbeatEnabled: true,
  heartbeatIntervalMins: 30,
  dreamEnabled: true,
  dreamIntervalHours: 6,
  pendingJournalEntries: 0,
  cronJobs: [],
  timezone: "Asia/Shanghai",
  timezoneMode: "manual",
};

describe("chief memory and archiving wire schema", () => {
  it("declares the idle window, timezone, and Dream schedule in the daemon config view", () => {
    const parsed = MutableDaemonConfigSchema.parse({
      ...baseConfig,
      chief: {
        sessionTtlMinutes: 45,
        timezone: "Asia/Shanghai",
        timezoneMode: "manual",
        dream: { enabled: true, cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
      },
    });

    // Declared keys, not unknown passthrough keys: the settings card reads them by name.
    expect(parsed.chief?.sessionTtlMinutes).toBe(45);
    expect(parsed.chief?.timezone).toBe("Asia/Shanghai");
    expect(parsed.chief?.timezoneMode).toBe("manual");
    expect(parsed.chief?.dream?.cron).toBe("0 3 * * *");
    expect(parsed.chief?.dream?.modelOverride).toBe("anthropic/claude-opus-4-6");
  });

  it("reads a config that never set them as unset", () => {
    const parsed = MutableDaemonConfigSchema.parse({
      ...baseConfig,
      chief: { dream: { enabled: true } },
    });

    expect(parsed.chief?.sessionTtlMinutes).toBeUndefined();
    expect(parsed.chief?.timezone).toBeUndefined();
    expect(parsed.chief?.timezoneMode).toBeUndefined();
    expect(parsed.chief?.dream?.cron).toBeUndefined();
    expect(parsed.chief?.dream?.modelOverride).toBeUndefined();
  });

  it("carries values the daemon rejects to the daemon instead of dropping the patch", () => {
    // The card shows the daemon's validation message, so a patch holding a bad value has to
    // survive the client schema and reach daemon.config.set.request.
    const patch = MutableDaemonConfigPatchSchema.parse({
      chief: {
        sessionTtlMinutes: -5,
        timezone: "Mars/Olympus",
        timezoneMode: "local",
        dream: { cron: "not a cron", modelOverride: "" },
      },
    });

    expect(patch.chief).toMatchObject({
      sessionTtlMinutes: -5,
      timezone: "Mars/Olympus",
      timezoneMode: "local",
      dream: { cron: "not a cron", modelOverride: "" },
    });
  });

  it("requires the effective timezone and mode on the Chief status payload", () => {
    expect(ChiefRuntimeStatusSchema.parse(chiefStatus)).toMatchObject({
      timezone: "Asia/Shanghai",
      timezoneMode: "manual",
    });

    const { timezone: _timezone, ...withoutTimezone } = chiefStatus;
    expect(ChiefRuntimeStatusSchema.safeParse(withoutTimezone).success).toBe(false);

    const message = { type: "chief.status.update", payload: { status: chiefStatus } };
    expect(SessionOutboundMessageSchema.safeParse(message).success).toBe(true);
    expect(GeneratedWSOutboundMessageSchema.safeParse({ type: "session", message }).success).toBe(
      true,
    );
  });

  it("rejects a status mode the daemon never reports", () => {
    // The daemon reports the mode in effect, which is always one of the two it honours.
    expect(
      ChiefRuntimeStatusSchema.safeParse({ ...chiefStatus, timezoneMode: "local" }).success,
    ).toBe(false);
  });
});
