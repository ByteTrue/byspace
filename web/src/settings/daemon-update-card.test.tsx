/**
 * @vitest-environment jsdom
 */
import React from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it } from "vitest";
import { i18n as testI18n } from "@/i18n/i18next";
import type {
  DaemonUpdateInstallResponse,
  DaemonUpdateProgressPhase,
  DaemonUpdateState,
  SessionOutboundMessage,
} from "@/protocol/messages";
import { DaemonUpdateCard, type DaemonUpdateClient } from "./daemon-update-card";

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
  client: DaemonUpdateClient;
  installCalls: string[];
  restartCalls: string[];
  emitProgress: (requestId: string, phase: DaemonUpdateProgressPhase) => void;
}

function isMessageOf<TType extends SessionOutboundMessage["type"]>(
  message: SessionOutboundMessage,
  type: TType,
): message is Extract<SessionOutboundMessage, { type: TType }> {
  return message.type === type;
}

function createFakeDaemonUpdate(options: {
  state: DaemonUpdateState;
  install: (requestId: string) => Promise<DaemonUpdateInstallResponse["payload"]>;
}): FakeDaemonUpdate {
  const listeners = new Set<(message: SessionOutboundMessage) => void>();
  const installCalls: string[] = [];
  const restartCalls: string[] = [];

  const client: DaemonUpdateClient = {
    getDaemonUpdateState: () => Promise.resolve(options.state),
    installDaemonUpdate: (requestId) => {
      installCalls.push(requestId);
      return options.install(requestId);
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
    client,
    installCalls,
    restartCalls,
    emitProgress(requestId, phase) {
      const message: SessionOutboundMessage = {
        type: "daemon.update.progress",
        payload: { requestId, phase, downloadedBytes: 0, totalBytes: 0 },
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
      <DaemonUpdateCard serverId="srv_1" client={fake.client} isConnected />
    </QueryClientProvider>,
  );
}

describe("DaemonUpdateCard", () => {
  afterEach(() => {
    cleanup();
  });

  it("triggers the daemon's install and renders the pending restart it returns", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      install: (requestId) =>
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

    expect(fake.installCalls).toHaveLength(1);
    expect(
      await screen.findByText("Version 0.34.0 is installed. Restart to run it."),
    ).toBeDefined();
    expect(screen.queryByTestId("host-page-update-error")).toBeNull();

    fireEvent.click(screen.getByTestId("host-page-update-restart-button"));

    await waitFor(() => expect(fake.restartCalls).toEqual(["settings_daemon_restart_srv_1"]));
  });

  it("renders the phase the daemon reports while the install runs", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      install: () => new Promise<DaemonUpdateInstallResponse["payload"]>(() => undefined),
    });
    renderCard(fake);

    await waitFor(() =>
      expect(screen.getByTestId("host-page-update-version").textContent).toBe("0.33.2"),
    );
    fireEvent.click(screen.getByTestId("host-page-update-button"));
    expect(screen.getByTestId("host-page-update-button").textContent).toContain("Checking...");

    act(() => {
      fake.emitProgress(fake.installCalls[0], "downloading");
    });

    expect(screen.getByTestId("host-page-update-button").textContent).toContain("Downloading...");
  });

  it("keeps a refused install visible and the card usable", async () => {
    const fake = createFakeDaemonUpdate({
      state: runningState,
      install: (requestId) =>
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

    await waitFor(() => expect(fake.installCalls).toHaveLength(2));
  });
});
