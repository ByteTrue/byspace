/**
 * @vitest-environment jsdom
 */
import React from "react";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";
import { DaemonLifecycleSection } from "./daemon-lifecycle-section";

const { configState, patchConfigMock } = vi.hoisted(() => ({
  configState: { config: null as MutableDaemonConfig | null },
  patchConfigMock: vi.fn(
    async (_patch: MutableDaemonConfigPatch): Promise<MutableDaemonConfig | undefined> => undefined,
  ),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/hooks/use-daemon-config", () => ({
  useDaemonConfig: () => ({
    config: configState.config,
    isLoading: false,
    patchConfig: patchConfigMock,
  }),
}));

function configWith(
  overrides: Partial<Pick<MutableDaemonConfig, "update" | "keepAwake" | "startAtLogin">> = {},
): MutableDaemonConfig {
  return {
    providers: {},
    metadataGeneration: { providers: [] },
    autoArchiveAfterMerge: false,
    idleRuntimeCleanup: true,
    appendSystemPrompt: "",
    update: {
      autoCheck: true,
      autoDownload: true,
      idleAutoRestart: true,
      checkIntervalMinutes: 360,
    },
    keepAwake: "system",
    startAtLogin: true,
    ...overrides,
  };
}

describe("DaemonLifecycleSection", () => {
  afterEach(() => {
    cleanup();
    configState.config = null;
    patchConfigMock.mockClear();
  });

  // The section is an ordinary settings section: it reads the daemon's configuration channel and
  // writes through it. The loopback-only desktop endpoint is gone, so nothing here fetches it.
  it("renders what the daemon's configuration reports and writes through that channel", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    configState.config = configWith({
      update: {
        autoCheck: false,
        autoDownload: true,
        idleAutoRestart: false,
        checkIntervalMinutes: 60,
      },
      keepAwake: "off",
      startAtLogin: false,
    });
    render(<DaemonLifecycleSection serverId="srv_1" />);

    expect(screen.getByTestId("daemon-lifecycle-auto-check").getAttribute("aria-checked")).toBe(
      "false",
    );
    expect(screen.getByTestId("daemon-lifecycle-auto-download").getAttribute("aria-checked")).toBe(
      "true",
    );
    expect(
      screen.getByTestId("daemon-lifecycle-idle-auto-restart").getAttribute("aria-checked"),
    ).toBe("false");
    expect(screen.getByTestId("daemon-lifecycle-start-at-login").getAttribute("aria-checked")).toBe(
      "false",
    );

    // One save at a time: a control is disabled while the daemon is answering, so each change
    // waits for the one before it to settle. The tab triggers act on mousedown, the switches on
    // click.
    const change = async (
      testID: string,
      expectedCalls: number,
      event: "click" | "mouseDown",
    ): Promise<void> => {
      const control = screen.getByTestId(testID);
      await waitFor(() => expect(control.hasAttribute("disabled")).toBe(false));
      fireEvent[event](control);
      await waitFor(() => expect(patchConfigMock).toHaveBeenCalledTimes(expectedCalls));
    };
    await change("daemon-lifecycle-auto-check", 1, "click");
    await change("daemon-lifecycle-start-at-login", 2, "click");
    await change("daemon-lifecycle-keep-awake-display", 3, "mouseDown");
    await change("daemon-lifecycle-check-interval-1440", 4, "mouseDown");

    expect(patchConfigMock).toHaveBeenNthCalledWith(1, { update: { autoCheck: true } });
    expect(patchConfigMock).toHaveBeenNthCalledWith(2, { startAtLogin: true });
    expect(patchConfigMock).toHaveBeenNthCalledWith(3, { keepAwake: "display" });
    expect(patchConfigMock).toHaveBeenNthCalledWith(4, {
      update: { checkIntervalMinutes: 1440 },
    });
    expect(fetchMock).not.toHaveBeenCalled();
    vi.unstubAllGlobals();
  });

  it("renders nothing before the daemon has answered and nothing for settings it does not report", () => {
    const { container, rerender } = render(<DaemonLifecycleSection serverId="srv_1" />);
    expect(container.textContent).toBe("");

    configState.config = configWith({
      update: undefined,
      keepAwake: undefined,
      startAtLogin: undefined,
    });
    rerender(<DaemonLifecycleSection serverId="srv_1" />);
    expect(container.textContent).toBe("");
  });
});
