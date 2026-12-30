/**
 * @vitest-environment jsdom
 */
import React from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it } from "vitest";
import { i18n as testI18n } from "@/i18n/i18next";
import type {
  DaemonUpdateCheckAndInstallResponse,
  DaemonUpdateProgressPhase,
  DaemonUpdateState,
  SessionOutboundMessage,
} from "@/protocol/messages";
import { DaemonUpdateCard, type DaemonUpdateConnection } from "./daemon-update-card";

void testI18n;

const runningState: DaemonUpdateState = {
  currentVersion: "0.33.2",
  installedVersion: null,
  pendingRestart: false,
  latestVersion: "0.34.0",
  updateAvailable: true,
  phase: "idle",
  downloadedBytes: 0,
  totalBytes: 0,
  error: null,
};

const pendingRestartState: DaemonUpdateState = {
  ...runningState,
  installedVersion: "0.34.0",
  pendingRestart: true,
  updateAvailable: false,
};

interface FakeDaemonUpdate {
  connection: DaemonUpdateConnection;
  checkAndInstallCalls: string[];
  restartCalls: string[];
  emitProgress: (
    requestId: string,
    phase: DaemonUpdateProgressPhase,
    downloadedBytes?: number,
    totalBytes?: number,
  ) => void;
}

function isMessageOf<TType extends SessionOutboundMessage["type"]>(
  message: SessionOutboundMessage,
  type: TType,
): message is Extract<SessionOutboundMessage, { type: TType }> {
  return message.type === type;
}

function createFakeDaemonUpdate(options: {
  state: DaemonUpdateState;
  checkAndInstall: (requestId: string) => Promise<DaemonUpdateCheckAndInstallResponse["payload"]>;
}): FakeDaemonUpdate {
  const listeners = new Set<(message: SessionOutboundMessage) => void>();
  const checkAndInstallCalls: string[] = [];
  const restartCalls: string[] = [];

  const connection: DaemonUpdateConnection = {
    getDaemonUpdateState: () => Promise.resolve(options.state),
    checkAndInstallDaemonUpdate: (requestId) => {
      checkAndInstallCalls.push(requestId);
      return options.checkAndInstall(requestId);
    },
    restartServer: (reason) => {
      restartCalls.push(reason);
      return Promise.resolve({ status: "restart_requested" });
    },
    on(type, handler) {
      const listener = (message: SessionOutboundMessage): void => {
        if (isMessageOf(message, type)) {
          handler(message);
        }
      };
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };

  return {
    connection,
    checkAndInstallCalls,
    restartCalls,
    emitProgress(requestId, phase, downloadedBytes = 0, totalBytes = 0) {
      const message: SessionOutboundMessage = {
        type: "daemon.update.progress",
        payload: { requestId, phase, downloadedBytes, totalBytes },
      };
      for (const listener of listeners) {
        listener(message);
      }
    },
  };
}

function renderCard(fake: FakeDaemonUpdate): void {
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <DaemonUpdateCard serverId="srv_1" connection={fake.connection} isConnected />
    </QueryClientProvider>,
  );
}

describe("DaemonUpdateCard", () => {
  afterEach(() => {
    cleanup();
  });

  it("follows a detached install to pending restart without sending another ask", async () => {
    let reads = 0;
    const fake = createFakeDaemonUpdate({
      state: runningState,
      checkAndInstall: () => Promise.reject(new Error("Connection lost")),
    });
    fake.connection.getDaemonUpdateState = async () => {
      reads++;
      if (reads === 1) return runningState;
      if (reads === 2) {
        return { ...runningState, phase: "downloading", downloadedBytes: 512, totalBytes: 1024 };
      }
      return pendingRestartState;
    };
    renderCard(fake);
    await screen.findByText("0.33.2");
    const button = screen.getByTestId("host-page-update-button");
    fireEvent.click(button);
    await waitFor(() => expect(button.textContent).toContain("50%"));
    expect(button.hasAttribute("disabled")).toBe(true);
    expect(screen.queryByTestId("host-page-update-error")).toBeNull();
    await screen.findByTestId("host-page-update-restart-button", {}, { timeout: 3500 });
    expect(fake.checkAndInstallCalls).toHaveLength(1);
  });

  it("renders a configuration-driven pending restart, which has no installed version", async () => {
    const fake = createFakeDaemonUpdate({
      state: { ...runningState, pendingRestart: true, updateAvailable: false },
      checkAndInstall: (requestId) =>
        Promise.resolve({ requestId, installed: false, refusal: null, state: runningState }),
    });
    renderCard(fake);

    await waitFor(() =>
      expect(screen.getByText("A configuration change is waiting for a restart.")).toBeDefined(),
    );
    expect(screen.getByTestId("host-page-update-restart-button")).toBeDefined();
  });

  it("triggers the daemon's one check-and-install operation and renders the pending restart it returns", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      checkAndInstall: (requestId) =>
        Promise.resolve({
          requestId,
          installed: true,
          refusal: null,
          state: pendingRestartState,
        }),
    });
    renderCard(fake);

    await waitFor(() =>
      expect(screen.getByTestId("host-page-update-version").textContent).toBe("0.33.2"),
    );
    expect(screen.getByText("Version 0.34.0 is available.")).toBeDefined();
    expect(screen.queryByTestId("host-page-update-restart-button")).toBeNull();

    fireEvent.click(screen.getByTestId("host-page-update-button"));

    expect(fake.checkAndInstallCalls).toHaveLength(1);
    expect(
      await screen.findByText("Version 0.34.0 is installed. Restart to run it."),
    ).toBeDefined();
    expect(screen.queryByTestId("host-page-update-error")).toBeNull();

    fireEvent.click(screen.getByTestId("host-page-update-restart-button"));

    await waitFor(() => expect(fake.restartCalls).toEqual(["settings_daemon_restart_srv_1"]));
  });

  it("renders the phase the daemon reports while the check runs", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      checkAndInstall: () =>
        new Promise<DaemonUpdateCheckAndInstallResponse["payload"]>(() => undefined),
    });
    renderCard(fake);

    await waitFor(() =>
      expect(screen.getByTestId("host-page-update-version").textContent).toBe("0.33.2"),
    );
    fireEvent.click(screen.getByTestId("host-page-update-button"));
    expect(screen.getByTestId("host-page-update-button").textContent).toContain("Checking...");

    act(() => {
      fake.emitProgress(fake.checkAndInstallCalls[0], "downloading");
    });

    expect(screen.getByTestId("host-page-update-button").textContent).toContain("Downloading...");
  });

  it("shows how much of the download has arrived", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      checkAndInstall: () =>
        new Promise<DaemonUpdateCheckAndInstallResponse["payload"]>(() => undefined),
    });
    renderCard(fake);

    await waitFor(() =>
      expect(screen.getByTestId("host-page-update-version").textContent).toBe("0.33.2"),
    );
    fireEvent.click(screen.getByTestId("host-page-update-button"));

    act(() => {
      fake.emitProgress(fake.checkAndInstallCalls[0], "downloading", 512, 1024);
    });

    expect(screen.getByTestId("host-page-update-button").textContent).toContain("50%");
  });

  // The daemon installs only when its own auto-download preference allows it. When it does not,
  // the answer reports the newer release and installed nothing: the card shows the release and
  // no failure, because nothing failed.
  it("reports the newer release and no failure when the daemon's answer installed nothing", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      checkAndInstall: (requestId) =>
        Promise.resolve({
          requestId,
          installed: false,
          refusal: null,
          state: runningState,
        }),
    });
    renderCard(fake);

    await waitFor(() =>
      expect(screen.getByTestId("host-page-update-version").textContent).toBe("0.33.2"),
    );
    fireEvent.click(screen.getByTestId("host-page-update-button"));

    await waitFor(() => expect(fake.checkAndInstallCalls).toHaveLength(1));
    expect(screen.getByText("Version 0.34.0 is available.")).toBeDefined();
    expect(screen.queryByTestId("host-page-update-error")).toBeNull();
    expect(screen.queryByTestId("host-page-update-restart-button")).toBeNull();
    expect(screen.getByTestId("host-page-update-button").textContent).toContain(
      "Check for updates",
    );
  });

  it("keeps a refused install visible and the card usable", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      checkAndInstall: (requestId) =>
        Promise.resolve({
          requestId,
          installed: false,
          refusal: "checksum_missing",
          state: runningState,
        }),
    });
    renderCard(fake);

    await waitFor(() =>
      expect(screen.getByTestId("host-page-update-version").textContent).toBe("0.33.2"),
    );
    fireEvent.click(screen.getByTestId("host-page-update-button"));

    const failure = await screen.findByTestId("host-page-update-error");
    expect(failure.textContent).toContain("The release publishes no checksum");
    expect(screen.queryByTestId("host-page-update-restart-button")).toBeNull();

    fireEvent.click(screen.getByTestId("host-page-update-button"));

    await waitFor(() => expect(fake.checkAndInstallCalls).toHaveLength(2));
  });
});
