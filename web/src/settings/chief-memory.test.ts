import type { TFunction } from "i18next";
import { describe, expect, it } from "vitest";
import type { ChiefConfig } from "@/protocol/messages";
import {
  buildChiefMemoryDraft,
  buildChiefMemoryPatch,
  chiefMemoryDraftHasUnsavedChanges,
  validateChiefMemoryDraft,
} from "./chief-memory";

const tStub = ((key: string) => key) as unknown as TFunction;

function chiefConfig(overrides: Partial<ChiefConfig>): ChiefConfig {
  return { provider: "pi", ...overrides };
}

describe("chief memory helpers", () => {
  it("reads the idle window the daemon would use, including the default", () => {
    expect(buildChiefMemoryDraft(undefined)).toEqual({
      idleWindowMinutes: "15",
      timezone: "",
      timezoneMode: "auto",
      dreamCron: "",
      dreamModelOverride: "",
    });
    expect(buildChiefMemoryDraft(chiefConfig({ sessionTtlMinutes: 0 })).idleWindowMinutes).toBe(
      "0",
    );
    expect(buildChiefMemoryDraft(chiefConfig({ sessionTtlMinutes: 30 })).idleWindowMinutes).toBe(
      "30",
    );
  });

  it("infers manual for a zone pinned without a mode, the way the daemon does", () => {
    expect(buildChiefMemoryDraft(chiefConfig({ timezone: "Europe/Berlin" })).timezoneMode).toBe(
      "manual",
    );
    expect(
      buildChiefMemoryDraft(chiefConfig({ timezone: "Europe/Berlin", timezoneMode: "auto" }))
        .timezoneMode,
    ).toBe("auto");
    expect(buildChiefMemoryDraft(chiefConfig({ timezoneMode: "manual" })).timezoneMode).toBe(
      "manual",
    );
  });

  it("falls back to the mode Chief schedules in when the stored mode is not one it honours", () => {
    // A hand-edited mode the daemon refuses: it reports the mode it actually runs in.
    expect(buildChiefMemoryDraft(chiefConfig({ timezoneMode: "utc" }), "manual").timezoneMode).toBe(
      "manual",
    );
    expect(buildChiefMemoryDraft(chiefConfig({ timezoneMode: "utc" }), "auto").timezoneMode).toBe(
      "auto",
    );
    // A mode the daemon honours is the stored one.
    expect(
      buildChiefMemoryDraft(
        chiefConfig({ timezoneMode: "auto", timezone: "Europe/Berlin" }),
        "manual",
      ).timezoneMode,
    ).toBe("auto");
  });

  it("resolves the timezone mode from the stored mode, the pin and the effective mode", () => {
    // A mode the daemon honours wins over anything the status reports.
    expect(
      buildChiefMemoryDraft(chiefConfig({ timezoneMode: "auto" }), "manual").timezoneMode,
    ).toBe("auto");
    expect(
      buildChiefMemoryDraft(
        chiefConfig({ timezoneMode: "manual", timezone: "Europe/Berlin" }),
        "auto",
      ).timezoneMode,
    ).toBe("manual");
    // No stored mode with a pinned zone is manual, whatever the status says.
    expect(
      buildChiefMemoryDraft(chiefConfig({ timezone: "Europe/Berlin" }), "auto").timezoneMode,
    ).toBe("manual");
    // No stored mode and no pin is whatever Chief schedules in.
    expect(buildChiefMemoryDraft(chiefConfig({}), "manual").timezoneMode).toBe("manual");
    expect(buildChiefMemoryDraft(chiefConfig({}), "auto").timezoneMode).toBe("auto");
    expect(buildChiefMemoryDraft(chiefConfig({}), undefined).timezoneMode).toBe("auto");
    // A stored mode the daemon does not honour is whatever Chief schedules in.
    expect(
      buildChiefMemoryDraft(
        chiefConfig({ timezoneMode: "utc", timezone: "Europe/Berlin" }),
        "manual",
      ).timezoneMode,
    ).toBe("manual");
    expect(
      buildChiefMemoryDraft(chiefConfig({ timezoneMode: "utc", timezone: "Europe/Berlin" }), "auto")
        .timezoneMode,
    ).toBe("auto");
  });

  it("patches the canonical idle window key and drops the pin in auto mode", () => {
    expect(
      buildChiefMemoryPatch({
        idleWindowMinutes: " 30 ",
        timezone: "Asia/Shanghai",
        timezoneMode: "auto",
        dreamCron: " 0 3 * * * ",
        dreamModelOverride: " anthropic/claude-opus-4-6 ",
      }),
    ).toEqual({
      sessionTtlMinutes: 30,
      timezone: "",
      timezoneMode: "auto",
      dream: { cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
    });

    expect(
      buildChiefMemoryPatch({
        idleWindowMinutes: "0",
        timezone: " Asia/Shanghai ",
        timezoneMode: "manual",
        dreamCron: "",
        dreamModelOverride: "",
      }),
    ).toEqual({
      sessionTtlMinutes: 0,
      timezone: "Asia/Shanghai",
      timezoneMode: "manual",
      dream: { cron: "", modelOverride: "" },
    });
  });

  it("stops only text that is no number at all, leaving the daemon to judge the rest", () => {
    const draft = {
      idleWindowMinutes: "abc",
      timezone: "",
      timezoneMode: "auto",
      dreamCron: "",
      dreamModelOverride: "",
    };
    expect(buildChiefMemoryPatch(draft)).toBeNull();
    expect(validateChiefMemoryDraft(draft, tStub).idleWindowError).toBe(
      "settings.host.chiefMemory.errors.invalidIdleWindow",
    );
    expect(
      validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "" }, tStub).idleWindowError,
    ).toBe("settings.host.chiefMemory.errors.requiredIdleWindow");
    // Negative and fractional windows reach the daemon, which rejects them with its own message.
    expect(validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "-5" }, tStub).hasErrors).toBe(
      false,
    );
    expect(validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "1.5" }, tStub).hasErrors).toBe(
      false,
    );
  });

  it("requires a zone in manual mode, where an empty pin would silently become the host zone", () => {
    const draft = {
      idleWindowMinutes: "15",
      timezone: "  ",
      timezoneMode: "manual",
      dreamCron: "",
      dreamModelOverride: "",
    };
    expect(validateChiefMemoryDraft(draft, tStub)).toEqual({
      idleWindowError: null,
      timezoneError: "settings.host.chiefMemory.errors.requiredTimezone",
      hasErrors: true,
    });
    expect(validateChiefMemoryDraft({ ...draft, timezoneMode: "auto" }, tStub).hasErrors).toBe(
      false,
    );
  });
});

describe("chief memory unsaved changes", () => {
  const seeded = {
    idleWindowMinutes: "15",
    timezone: "Europe/Berlin",
    timezoneMode: "manual",
    dreamCron: "0 3 * * *",
    dreamModelOverride: "",
  };
  const savedAuto = { ...seeded, timezone: "", timezoneMode: "auto" };

  it("is clean once auto mode has dropped the pin the daemon no longer holds", () => {
    expect(chiefMemoryDraftHasUnsavedChanges(seeded, seeded)).toBe(false);
    // Saving in auto mode leaves the pin in the draft, and the daemon now holds no zone.
    expect(chiefMemoryDraftHasUnsavedChanges({ ...seeded, timezoneMode: "auto" }, savedAuto)).toBe(
      false,
    );
    // Switching to auto is a change until it is saved, and switching back re-pins the zone.
    expect(chiefMemoryDraftHasUnsavedChanges({ ...seeded, timezoneMode: "auto" }, seeded)).toBe(
      true,
    );
    expect(chiefMemoryDraftHasUnsavedChanges(seeded, savedAuto)).toBe(true);
  });

  it("ignores the whitespace and number formatting the patch normalises away", () => {
    expect(
      chiefMemoryDraftHasUnsavedChanges(
        {
          ...seeded,
          idleWindowMinutes: " 15 ",
          timezone: " Europe/Berlin ",
          dreamCron: " 0 3 * * * ",
          dreamModelOverride: "  ",
        },
        seeded,
      ),
    ).toBe(false);
    expect(chiefMemoryDraftHasUnsavedChanges({ ...seeded, idleWindowMinutes: "015" }, seeded)).toBe(
      false,
    );
    expect(chiefMemoryDraftHasUnsavedChanges({ ...seeded, idleWindowMinutes: "16" }, seeded)).toBe(
      true,
    );
    expect(
      chiefMemoryDraftHasUnsavedChanges({ ...seeded, timezone: "Asia/Shanghai" }, seeded),
    ).toBe(true);
  });

  it("counts a window the patch cannot read, so Reset can discard it", () => {
    expect(chiefMemoryDraftHasUnsavedChanges({ ...seeded, idleWindowMinutes: "abc" }, seeded)).toBe(
      true,
    );
    expect(chiefMemoryDraftHasUnsavedChanges({ ...seeded, idleWindowMinutes: "" }, seeded)).toBe(
      true,
    );
  });
});
