import type { DaemonConnection } from "@/daemon/daemon-connection";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { interruptibleHost } from "../support/helpers/interruptible-host";
import { expect, test } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { preparePairingHost } from "../support/helpers/pair-device";
import { seedVisitHosts } from "../support/helpers/settings-visit";
import { openSettingsHostSection, selectSettingsHost } from "../support/helpers/settings";

test("Host B retains the draft and checks the invitation before sharing after reconnect", async ({
  page,
}) => {
  test.slow();
  const host = await startIsolatedHostDaemon("devices-recovery", {
    mutableRelay: { enabled: true },
  });
  let manager: DaemonConnection | undefined;
  try {
    manager = await connectToDaemon<DaemonConnection>({
      port: host.port,
      connectionIdPrefix: "manager",
    });
    const network = await interruptibleHost(page, host.port);
    await seedVisitHosts(page, host);
    await gotoAppShell(page);
    await openSettings(page);
    await selectSettingsHost(page, host.serverId);
    await openSettingsHostSection(page, host.serverId, "devices");
    const pair = page.getByTestId("devices-pair-button");
    await expect(pair).toBeVisible();
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.getByTestId("settings-detail-pane")).toHaveCount(0);
    await expect(pair).toBeVisible();
    await expect(
      page.locator(
        '[data-testid="devices-pair-button"],[data-testid="host-page-pair-device-row"],[data-testid="devices-connectivity-card"]',
      ),
    ).toHaveText([/Pair or invite/, /Pair a device/, /Tailscale/]);
    const regular = page.getByTestId("host-page-pair-device-row");
    await regular.click();
    await expect(page.getByTestId("host-page-pair-device-card")).toBeVisible();
    await page.goBack();
    await expect(regular).toBeFocused();
    await pair.click();
    await page.getByTestId("pair-or-invite-audience-other").click();
    const name = page.getByTestId("pair-or-invite-name");
    await name.fill("Test tablet");
    await network.interrupt();
    await expect(name).toHaveValue("Test tablet");
    await expect(page.getByTestId("pair-or-invite-create")).toBeDisabled();
    network.resume();
    await expect(name).toBeEditable();
    await expect(name).toHaveValue("Test tablet");
    expect(network.creates()).toBe(0);
    await expect(page.getByTestId("pair-or-invite-create")).toBeEnabled();
    await page.getByTestId("pair-or-invite-create").click();
    const link = page.getByTestId("pair-or-invite-link");
    await expect(link).toBeVisible();
    const [pending] = (await manager.listAccessInvitations()).invitations;
    await network.interrupt();
    await expect(page.getByTestId("pair-or-invite-sheet")).toBeVisible();
    await expect(link).toHaveCount(0);
    await expect(page.getByTestId("pair-or-invite-copy")).toHaveCount(0);
    await expect(page.getByRole("img", { name: /QR code/i })).toHaveCount(0);
    await manager.revokeAccessInvitation(pending.id);
    network.resume();
    await expect(page.getByTestId("pair-or-invite-inactive")).toBeVisible();
    await expect(link).toHaveCount(0);
    expect(network.creates()).toBe(1);
    const url = page.url();
    await page.goBack();
    await expect(page.getByTestId("pair-or-invite-sheet")).toHaveCount(0);
    await expect(page).toHaveURL(url);
    await expect(pair).toBeFocused();
    const control = page.getByRole("switch", { name: "Enable access control" });
    await control.click();
    await page.getByTestId("enable-access-control-cancel").click();
    await expect(control).toBeFocused();
    await expect(control).not.toBeChecked();
    const password = page.getByTestId("devices-password-row");
    await password.click();
    await page.getByTestId("daemon-password-new-input").fill("unsubmitted");
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("daemon-password-sheet")).toHaveCount(0);
    await expect(password).toBeFocused();
    expect((await manager.getAccessStatus()).policy.mode).toBe("open");
  } finally {
    await manager?.close().catch(() => undefined);
    await host.close();
  }
});

test("cold Devices waits for Host B and retries a refused handshake without offering legacy pairing", async ({
  page,
}) => {
  test.slow();
  const host = await startIsolatedHostDaemon("devices-refusal");
  try {
    const manager = await connectToDaemon<DaemonConnection>({
      port: host.port,
      connectionIdPrefix: "owner",
    });
    const password = "test-devices-password";
    try {
      await manager.setDaemonPassword({ password });
    } finally {
      await manager.close();
    }
    let down = true;
    await page.routeWebSocket(wsRoutePatternForPort(String(host.port)), async (socket) => {
      if (down) await socket.close({ code: 1012 });
      else socket.connectToServer();
    });
    await seedVisitHosts(page, host);
    await gotoAppShell(page);
    await openSettings(page);
    await selectSettingsHost(page, host.serverId);
    await openSettingsHostSection(page, host.serverId, "devices");
    const retry = page.getByTestId("host-connection-failure-retry");
    await expect(retry).toBeVisible();
    await expect(page.getByTestId("devices-pair-button")).toHaveCount(0);
    await expect(page.getByTestId("devices-connectivity-card")).toHaveCount(0);
    down = false;
    await retry.click();
    await page.getByTestId("host-refusal-sheet-dismiss").click();
    await expect(page.getByTestId("devices-pair-button")).toHaveCount(0);
    await page.getByTestId("host-connection-error-primary-action").click();
    await page.getByTestId("host-refusal-password-input").fill(password);
    await page.getByTestId("host-refusal-primary").click();
    await expect(
      page.getByTestId("devices-shared-access-card").getByTestId("devices-pair-button"),
    ).toBeEnabled();
    await expect(page.getByTestId("host-connection-error")).toHaveCount(0);
  } finally {
    await host.close();
  }
});

test("Devices tracks a second client joining and disconnecting without reopening the page", async ({
  page,
}) => {
  const host = await startIsolatedHostDaemon("devices-live-clients");
  try {
    await preparePairingHost(page, host);
    const clients = page.getByTestId("devices-connected-clients-card");
    await expect(clients).toContainText("This device");
    const peer = await connectToDaemon<DaemonConnection>({
      port: host.port,
      connectionIdPrefix: "second-device",
    });
    let sessionId: string;
    try {
      const { sessions } = await peer.listConnectedClients({ observe: false });
      const current = sessions.find((session) => session.isCurrentSession);
      if (!current) throw new Error("Missing second client session");
      sessionId = current.sessionId;
      await expect(clients.getByTestId(`devices-client-${sessionId}`)).toBeVisible();
    } finally {
      await peer.close();
    }
    // The daemon keeps disconnected sessions for its reconnect grace period.
    await expect(clients.getByTestId(`devices-client-reconnecting-${sessionId}`)).toBeVisible();
  } finally {
    await host.close();
  }
});
