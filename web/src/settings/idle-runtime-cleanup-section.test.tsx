/**
 * @vitest-environment jsdom
 */
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { MutableDaemonConfig, MutableDaemonConfigPatch } from "@/protocol/messages";
import {
  buildIdleRuntimeCleanupPatch,
  IdleRuntimeCleanupSection,
  isIdleRuntimeCleanupEnabled,
} from "./idle-runtime-cleanup-section";

const { configState, patchConfigMock } = vi.hoisted(() => ({
  configState: {
    config: null as MutableDaemonConfig | null,
    isLoading: false,
  },
  patchConfigMock: vi.fn(
    async (_patch: MutableDaemonConfigPatch): Promise<MutableDaemonConfig | undefined> => undefined,
  ),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string) => key,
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

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function configWith(idleRuntimeCleanup?: boolean): MutableDaemonConfig {
  return {
    providers: {},
    metadataGeneration: { providers: [] },
    autoArchiveAfterMerge: false,
    appendSystemPrompt: "",
    ...(idleRuntimeCleanup === undefined ? {} : { idleRuntimeCleanup }),
  };
}

describe("idle runtime cleanup helpers", () => {
  it("reads the setting the way the daemon does: on unless it is explicitly off", () => {
    expect(isIdleRuntimeCleanupEnabled(null)).toBe(true);
    expect(isIdleRuntimeCleanupEnabled(configWith())).toBe(true);
    expect(isIdleRuntimeCleanupEnabled(configWith(true))).toBe(true);
    expect(isIdleRuntimeCleanupEnabled(configWith(false))).toBe(false);
  });

  it("patches only the flat idleRuntimeCleanup key", () => {
    expect(buildIdleRuntimeCleanupPatch(false)).toEqual({ idleRuntimeCleanup: false });
    expect(buildIdleRuntimeCleanupPatch(true)).toEqual({ idleRuntimeCleanup: true });
  });
});

describe("IdleRuntimeCleanupSection component", () => {
  let container: HTMLDivElement;
  let root: Root;

  const render = async () => {
    await act(async () => {
      root.render(<IdleRuntimeCleanupSection serverId="srv-1" />);
    });
  };

  const switchElement = () =>
    container.querySelector(
      '[data-testid="idle-runtime-cleanup-switch"]',
    ) as HTMLButtonElement | null;

  const clickSwitch = async () => {
    await act(async () => {
      switchElement()?.click();
    });
  };

  beforeEach(() => {
    configState.config = configWith(true);
    configState.isLoading = false;
    patchConfigMock.mockReset();
    patchConfigMock.mockResolvedValue(undefined);
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
  });

  it("renders the card, its explanation and the current setting", async () => {
    await render();

    expect(container.querySelector('[data-testid="idle-runtime-cleanup-section"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="idle-runtime-cleanup-card"]')).not.toBeNull();
    expect(container.textContent).toContain("settings.host.agents.idleRuntimeCleanup.title");
    expect(container.textContent).toContain("settings.host.agents.idleRuntimeCleanup.description");
    expect(switchElement()?.getAttribute("aria-checked")).toBe("true");
    expect(container.querySelector('[data-testid="idle-runtime-cleanup-save-error"]')).toBeNull();
  });

  it("renders the switch off when the daemon reports collection off", async () => {
    configState.config = configWith(false);
    await render();

    expect(switchElement()?.getAttribute("aria-checked")).toBe("false");
  });

  it("patches the setting immediately and keeps the switch disabled while the patch is in flight", async () => {
    const pending = deferred<MutableDaemonConfig | undefined>();
    patchConfigMock.mockReturnValueOnce(pending.promise);
    await render();

    await clickSwitch();

    expect(patchConfigMock).toHaveBeenCalledTimes(1);
    expect(patchConfigMock).toHaveBeenCalledWith({ idleRuntimeCleanup: false });
    expect(switchElement()?.disabled).toBe(true);

    await act(async () => {
      pending.resolve(configWith(false));
      await pending.promise;
    });

    expect(switchElement()?.disabled).toBe(false);
  });

  it("shows the save error and leaves the switch on the persisted value when the patch fails", async () => {
    patchConfigMock.mockRejectedValueOnce(new Error("daemon unreachable"));
    await render();

    await clickSwitch();

    const alert = container.querySelector('[data-testid="idle-runtime-cleanup-save-error"]');
    expect(alert).not.toBeNull();
    expect(alert?.textContent).toContain(
      "settings.host.agents.idleRuntimeCleanup.errors.saveTitle",
    );
    expect(alert?.textContent).toContain("daemon unreachable");
    expect(switchElement()?.getAttribute("aria-checked")).toBe("true");
    expect(switchElement()?.disabled).toBe(false);
  });

  it("clears a previous error on the next toggle", async () => {
    patchConfigMock.mockRejectedValueOnce(new Error("daemon unreachable"));
    await render();
    await clickSwitch();
    expect(
      container.querySelector('[data-testid="idle-runtime-cleanup-save-error"]'),
    ).not.toBeNull();

    await clickSwitch();

    expect(container.querySelector('[data-testid="idle-runtime-cleanup-save-error"]')).toBeNull();
    expect(patchConfigMock).toHaveBeenLastCalledWith({ idleRuntimeCleanup: false });
  });

  it("shows a loading state until the daemon config arrives", async () => {
    configState.config = null;
    configState.isLoading = true;
    await render();

    expect(container.querySelector('[data-testid="idle-runtime-cleanup-loading"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="idle-runtime-cleanup-card"]')).toBeNull();
  });
});
