import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { afterEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { DaemonSessionSummary } from "@/protocol/messages";
import { ConnectedClientsCard } from "./connected-clients-section";
import { DevicesAccessCard } from "./devices-access-section";

let root: Root | undefined;
afterEach(() => {
  flushSync(() => root?.unmount());
  document.body.replaceChildren();
  vi.restoreAllMocks();
});

function render(element: React.ReactElement) {
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() => root!.render(<I18nextProvider i18n={i18n}>{element}</I18nextProvider>));
}

function session(overrides: Partial<DaemonSessionSummary>): DaemonSessionSummary {
  return {
    sessionId: "sess_default",
    principalId: "owner",
    isCurrentSession: false,
    name: null,
    platform: null,
    clientType: "browser",
    appVersion: "0.37.1",
    transport: "direct",
    authMethod: "unprotected",
    permissions: [
      "daemon.read",
      "daemon.manage",
      "tunnel.manage",
      "access.manage",
      "workspace.read",
      "workspace.write",
      "workspace.manage",
      "automation.manage",
    ],
    connectedAt: new Date().toISOString(),
    socketCount: 1,
    ...overrides,
  };
}

it("renders connected clients with current-session marking, transport, and auth", async () => {
  await i18n.changeLanguage("en");
  render(
    <ConnectedClientsCard
      state={{
        status: "ready",
        sessions: [
          session({
            sessionId: "sess_current",
            isCurrentSession: true,
            authMethod: "local_credential",
          }),
          session({
            sessionId: "sess_phone",
            clientType: "mobile",
            transport: "relay",
            name: "Phone",
            authMethod: "password",
          }),
        ],
      }}
    />,
  );
  const currentRow = page.getByTestId("devices-client-sess_current");
  await expect.element(currentRow).toBeVisible();
  await expect.element(currentRow).toHaveTextContent("This device");
  await expect.element(currentRow).toHaveTextContent("Direct");
  await expect.element(currentRow).toHaveTextContent("Full access");

  const phoneRow = page.getByTestId("devices-client-sess_phone");
  await expect.element(phoneRow).toHaveTextContent("Phone");
  await expect.element(phoneRow).toHaveTextContent("Relay");
  await expect.element(phoneRow).toHaveTextContent("Full access");
});

it("shows empty, loading, and unsupported connected-clients states", async () => {
  await i18n.changeLanguage("en");
  render(<ConnectedClientsCard state={{ status: "ready", sessions: [] }} />);
  await expect
    .element(page.getByTestId("devices-clients-empty"))
    .toHaveTextContent("No connected devices");
  flushSync(() => root!.unmount());
  document.body.replaceChildren();
  render(<ConnectedClientsCard state={{ status: "loading" }} />);
  await expect
    .element(page.getByTestId("devices-clients-loading"))
    .toHaveTextContent("Loading devices...");
});

it("shows password status and opens set or change mode from the row", async () => {
  await i18n.changeLanguage("en");
  const onOpen = vi.fn();
  const fullPermissions = session({}).permissions;
  const serverInfo = {
    features: { daemonPasswordManagement: true, connectedClients: true },
    permissions: fullPermissions,
    passwordConfigured: false,
    passwordManagedByEnv: false,
  };
  render(<DevicesAccessCard serverInfo={serverInfo} isOnline onOpenPassword={onOpen} />);
  const row = page.getByTestId("devices-password-row");
  await expect.element(row).toHaveTextContent("Not set");
  await expect.element(row).toHaveTextContent("Anyone with a pairing link can connect");
  await row.click();
  expect(onOpen).toHaveBeenLastCalledWith("set");

  flushSync(() => root!.unmount());
  document.body.replaceChildren();
  render(
    <DevicesAccessCard
      serverInfo={{ ...serverInfo, passwordConfigured: true }}
      isOnline
      onOpenPassword={onOpen}
    />,
  );
  const setRow = page.getByTestId("devices-password-row");
  await expect.element(setRow).toHaveTextContent("Set");
  await setRow.click();
  expect(onOpen).toHaveBeenLastCalledWith("change");

  flushSync(() => root!.unmount());
  document.body.replaceChildren();
  render(
    <DevicesAccessCard
      serverInfo={{ ...serverInfo, passwordConfigured: true, passwordManagedByEnv: true }}
      isOnline
      onOpenPassword={onOpen}
    />,
  );
  const envRow = page.getByTestId("devices-password-row");
  await expect.element(envRow).toHaveTextContent("Set by environment");
  await expect.element(envRow).toBeDisabled();
});
