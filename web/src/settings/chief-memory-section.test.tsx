/**
 * @vitest-environment jsdom
 */
import { act, cleanup, fireEvent, render } from "@testing-library/react";
import React from "react";
import type { TFunction } from "i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  ChiefRuntimeStatus,
  MutableDaemonConfig,
  MutableDaemonConfigPatch,
} from "@/protocol/messages";
import {
  buildChiefMemoryDraft,
  buildChiefMemoryPatch,
  ChiefMemorySection,
  validateChiefMemoryDraft,
} from "./chief-memory-section";

const { configState, patchConfigMock, chiefStatusState } = vi.hoisted(() => ({
  configState: {
    config: null as MutableDaemonConfig | null,
    isLoading: false,
  },
  patchConfigMock: vi.fn(
    async (_patch: MutableDaemonConfigPatch): Promise<MutableDaemonConfig | undefined> => undefined,
  ),
  chiefStatusState: {
    status: null as ChiefRuntimeStatus | null,
    isLoading: false,
    error: null as string | null,
    refresh: vi.fn(async () => null),
    trigger: vi.fn(),
  },
}));

const tStub = ((key: string) => key) as unknown as TFunction;

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, options?: { zone?: string }) =>
      options?.zone ? `${key} ${options.zone}` : key,
  }),
}));

vi.mock("@/components/settings/headings/settings-section", () => ({
  SettingsSection: ({
    title,
    children,
    testID,
  }: {
    title: string;
    children: React.ReactNode;
    testID?: string;
  }) => (
    <section data-testid={testID}>
      <h2>{title}</h2>
      {children}
    </section>
  ),
}));

vi.mock("@/hooks/use-daemon-config", () => ({
  useDaemonConfig: () => ({
    config: configState.config,
    isLoading: configState.isLoading,
    patchConfig: patchConfigMock,
  }),
}));

vi.mock("@/chief/use-chief-missions", () => ({
  useChiefStatus: () => chiefStatusState,
}));

function configWithChief(chief: Record<string, unknown>): MutableDaemonConfig {
  return {
    providers: {},
    metadataGeneration: { providers: [] },
    chief,
  } as unknown as MutableDaemonConfig;
}

function statusWith(timezone: string, timezoneMode: "auto" | "manual"): ChiefRuntimeStatus {
  return { timezone, timezoneMode } as unknown as ChiefRuntimeStatus;
}

describe("chief memory helpers", () => {
  it("reads the idle window the daemon would use, including the alias and the default", () => {
    expect(buildChiefMemoryDraft(undefined)).toEqual({
      idleWindowMinutes: "15",
      timezone: "",
      timezoneMode: "auto",
      dreamCron: "",
      dreamModelOverride: "",
    });
    expect(buildChiefMemoryDraft({ sessionTtlMinutes: 0 } as never).idleWindowMinutes).toBe("0");
    expect(buildChiefMemoryDraft({ idleCompactAfterMinutes: 30 } as never).idleWindowMinutes).toBe(
      "30",
    );
    // The canonical key wins over the alias, the way the daemon reads it.
    expect(
      buildChiefMemoryDraft({ sessionTtlMinutes: 5, idleCompactAfterMinutes: 30 } as never)
        .idleWindowMinutes,
    ).toBe("5");
  });

  it("infers manual for a zone pinned without a mode, the way the daemon does", () => {
    expect(buildChiefMemoryDraft({ timezone: "Europe/Berlin" } as never).timezoneMode).toBe(
      "manual",
    );
    expect(
      buildChiefMemoryDraft({ timezone: "Europe/Berlin", timezoneMode: "auto" } as never)
        .timezoneMode,
    ).toBe("auto");
    expect(buildChiefMemoryDraft({ timezoneMode: "manual" } as never).timezoneMode).toBe("manual");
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
    expect(validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "" }, tStub).hasErrors).toBe(
      true,
    );
    // Negative and fractional windows reach the daemon, which rejects them with its own message.
    expect(validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "-5" }, tStub).hasErrors).toBe(
      false,
    );
    expect(validateChiefMemoryDraft({ ...draft, idleWindowMinutes: "1.5" }, tStub).hasErrors).toBe(
      false,
    );
  });
});

describe("ChiefMemorySection component", () => {
  const byTestId = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
  const input = (id: string) => byTestId(id) as HTMLInputElement;
  const change = (id: string, value: string) => fireEvent.change(input(id), { target: { value } });
  const selectMode = (mode: "auto" | "manual") => {
    const trigger = byTestId(`chief-memory-timezone-mode-${mode}`) as HTMLElement;
    fireEvent.mouseDown(trigger, { button: 0 });
    fireEvent.click(trigger);
  };
  const save = async () => {
    await act(async () => {
      fireEvent.click(byTestId("chief-memory-save") as HTMLElement);
    });
  };

  const renderSection = () => render(<ChiefMemorySection serverId="srv-1" />);

  beforeEach(() => {
    configState.config = configWithChief({
      sessionTtlMinutes: 45,
      timezone: "Asia/Shanghai",
      timezoneMode: "manual",
      dream: { cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
    });
    configState.isLoading = false;
    chiefStatusState.status = statusWith("Asia/Shanghai", "manual");
    patchConfigMock.mockReset();
    patchConfigMock.mockResolvedValue(undefined);
    chiefStatusState.refresh.mockClear();
  });

  afterEach(() => {
    cleanup();
  });

  it("renders the persisted values and the zone Chief schedules in", () => {
    renderSection();

    expect(byTestId("chief-memory-section")).not.toBeNull();
    expect(input("chief-memory-idle-window-input").value).toBe("45");
    expect(input("chief-memory-timezone-input").value).toBe("Asia/Shanghai");
    expect(input("chief-memory-dream-cron-input").value).toBe("0 3 * * *");
    expect(input("chief-memory-dream-model-override-input").value).toBe(
      "anthropic/claude-opus-4-6",
    );
    expect(byTestId("chief-memory-timezone-mode-manual")?.getAttribute("aria-selected")).toBe(
      "true",
    );
    expect(byTestId("chief-memory-effective-timezone")?.textContent).toBe(
      "settings.host.chiefMemory.timezone.effective Asia/Shanghai",
    );
    expect(byTestId("chief-memory-save-error")).toBeNull();
  });

  it("edits the idle window and saves it under the canonical key", async () => {
    renderSection();

    change("chief-memory-idle-window-input", "30");
    await save();

    expect(patchConfigMock).toHaveBeenCalledTimes(1);
    expect(patchConfigMock).toHaveBeenCalledWith({
      chief: {
        sessionTtlMinutes: 30,
        timezone: "Asia/Shanghai",
        timezoneMode: "manual",
        dream: { cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
      },
    });
    expect(chiefStatusState.refresh).toHaveBeenCalledTimes(1);
  });

  it("edits the timezone in manual mode and saves it", async () => {
    renderSection();

    change("chief-memory-timezone-input", " Europe/Berlin ");
    await save();

    expect(patchConfigMock).toHaveBeenCalledWith({
      chief: expect.objectContaining({ timezone: "Europe/Berlin", timezoneMode: "manual" }),
    });
  });

  it("disables the timezone field in auto mode and shows the detected zone", () => {
    configState.config = configWithChief({ sessionTtlMinutes: 45 });
    chiefStatusState.status = statusWith("Asia/Singapore", "auto");
    renderSection();

    expect(byTestId("chief-memory-timezone-mode-auto")?.getAttribute("aria-selected")).toBe("true");
    expect(input("chief-memory-timezone-input").disabled).toBe(true);
    expect(input("chief-memory-timezone-input").value).toBe("Asia/Singapore");
    expect(byTestId("chief-memory-effective-timezone")?.textContent).toContain("Asia/Singapore");
  });

  it("enables the timezone field and pins it when the mode switches to manual", async () => {
    configState.config = configWithChief({ sessionTtlMinutes: 45 });
    chiefStatusState.status = statusWith("Asia/Singapore", "auto");
    renderSection();

    selectMode("manual");
    change("chief-memory-timezone-input", "Europe/Berlin");
    await save();

    expect(input("chief-memory-timezone-input").disabled).toBe(false);
    expect(patchConfigMock).toHaveBeenCalledWith({
      chief: {
        sessionTtlMinutes: 45,
        timezone: "Europe/Berlin",
        timezoneMode: "manual",
        dream: { cron: "", modelOverride: "" },
      },
    });
  });

  it("drops the pin when the mode switches back to auto", async () => {
    renderSection();

    selectMode("auto");
    await save();

    expect(patchConfigMock).toHaveBeenCalledWith({
      chief: {
        sessionTtlMinutes: 45,
        timezone: "",
        timezoneMode: "auto",
        dream: { cron: "0 3 * * *", modelOverride: "anthropic/claude-opus-4-6" },
      },
    });
  });

  it("edits Dream's cron and saves it", async () => {
    renderSection();

    change("chief-memory-dream-cron-input", "30 2 * * 1");
    await save();

    expect(patchConfigMock).toHaveBeenCalledWith({
      chief: expect.objectContaining({
        dream: { cron: "30 2 * * 1", modelOverride: "anthropic/claude-opus-4-6" },
      }),
    });
  });

  it("edits Dream's model override and saves it", async () => {
    renderSection();

    change("chief-memory-dream-model-override-input", "openai/gpt-5");
    await save();

    expect(patchConfigMock).toHaveBeenCalledWith({
      chief: expect.objectContaining({
        dream: { cron: "0 3 * * *", modelOverride: "openai/gpt-5" },
      }),
    });
  });

  it("shows an inline error and blocks the save when the idle window is not a number", async () => {
    renderSection();

    change("chief-memory-idle-window-input", "");
    await save();

    expect(byTestId("chief-memory-idle-window-error")?.textContent).toBe(
      "settings.host.chiefMemory.errors.invalidIdleWindow",
    );
    expect((byTestId("chief-memory-save") as HTMLButtonElement).disabled).toBe(true);
    expect(patchConfigMock).not.toHaveBeenCalled();
  });

  it("surfaces the daemon's validation message when a rejected value is saved", async () => {
    patchConfigMock.mockRejectedValueOnce(
      new Error("chief.sessionTtlMinutes: must be a non-negative integer"),
    );
    renderSection();

    change("chief-memory-idle-window-input", "-5");
    await save();

    expect(patchConfigMock).toHaveBeenCalledWith({
      chief: expect.objectContaining({ sessionTtlMinutes: -5 }),
    });
    const alert = byTestId("chief-memory-save-error");
    expect(alert?.textContent).toContain("settings.host.chiefMemory.errors.saveTitle");
    expect(alert?.textContent).toContain("chief.sessionTtlMinutes: must be a non-negative integer");
    // The rejected draft stays on screen so the user can correct it.
    expect(input("chief-memory-idle-window-input").value).toBe("-5");
  });

  it("clears the save error on the next edit and resets the draft to the persisted values", async () => {
    patchConfigMock.mockRejectedValueOnce(
      new Error('chief.timezone: unknown time zone "Mars/Olympus"'),
    );
    renderSection();

    change("chief-memory-timezone-input", "Mars/Olympus");
    await save();
    expect(byTestId("chief-memory-save-error")).not.toBeNull();

    change("chief-memory-dream-cron-input", "0 4 * * *");
    expect(byTestId("chief-memory-save-error")).toBeNull();

    fireEvent.click(byTestId("chief-memory-reset") as HTMLElement);
    expect(input("chief-memory-timezone-input").value).toBe("Asia/Shanghai");
    expect(input("chief-memory-dream-cron-input").value).toBe("0 3 * * *");
    expect((byTestId("chief-memory-save") as HTMLButtonElement).disabled).toBe(true);
  });

  it("shows a loading state until the daemon config arrives", () => {
    configState.config = null;
    configState.isLoading = true;
    renderSection();

    expect(byTestId("chief-memory-loading")).not.toBeNull();
    expect(byTestId("chief-memory-card")).toBeNull();
  });
});
