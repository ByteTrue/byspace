import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { getServerId } from "../support/helpers/server-id";
import {
  openHostSection,
  openSettingsHost,
  seedSavedSettingsHosts,
} from "../support/helpers/settings";

async function openLifecycleSettings(page: Page): Promise<void> {
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openHostSection(page, getServerId(), "daemon");
}

test("shows lifecycle settings when cleared Chief options are returned by the daemon", async ({
  page,
}, testInfo) => {
  const host = await startIsolatedHostDaemon("srv_lifecycle_null_config", {
    daemonConfig: { chief: { workspace: null, providerOptions: null } },
  });
  try {
    await seedSavedSettingsHosts(page, [
      {
        serverId: host.serverId,
        label: "Lifecycle settings",
        endpoint: `127.0.0.1:${host.port}`,
      },
    ]);
    await page.goto(`/settings/hosts/${host.serverId}/daemon`);
    await expect(page.getByTestId("daemon-lifecycle-start-at-login")).toBeVisible();
    await expect(page.getByTestId("daemon-lifecycle-auto-check")).toBeVisible();
    await expect(page.getByTestId("daemon-lifecycle-auto-download")).toBeVisible();
    await expect(page.getByTestId("daemon-lifecycle-idle-auto-restart")).toBeVisible();
    await expect(page.getByTestId("daemon-config-load-error")).toHaveCount(0);
    const section = page.getByTestId("daemon-lifecycle-section");
    await section.screenshot({ path: testInfo.outputPath("lifecycle-desktop.png") });
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.getByTestId("daemon-lifecycle-start-at-login")).toBeVisible();
    await section.screenshot({ path: testInfo.outputPath("lifecycle-compact.png") });
  } finally {
    await host.close();
  }
});

async function interceptConfig(page: Page, fail: boolean) {
  const controls: {
    failReads: boolean;
    holdReads: boolean;
    releaseResponse?: () => void;
    disconnect?: () => Promise<void>;
  } = { failReads: fail, holdReads: false };

  // Fault injection only: all requests and responses use the real daemon. Corrupt one required
  // field to exercise validation failure, then hold a genuine response to observe retry progress.
  await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
    const server = browser.connectToServer();
    controls.disconnect = () => browser.close({ code: 1012, reason: "Configuration refresh test" });
    browser.onMessage((message) => server.send(message));
    server.onMessage(async (message) => {
      if (typeof message !== "string") {
        browser.send(message);
        return;
      }
      const envelope = JSON.parse(message);
      if (envelope.message?.type !== "get_daemon_config_response") {
        browser.send(message);
        return;
      }
      if (controls.holdReads) {
        controls.holdReads = false;
        await new Promise<void>((resolve) => {
          controls.releaseResponse = resolve;
        });
      }
      if (controls.failReads) {
        envelope.message.payload.config.startAtLogin = null;
        browser.send(JSON.stringify(envelope));
        return;
      }
      browser.send(message);
    });
  });

  return controls;
}

for (const { section, controls } of [
  { section: "chief", controls: ["chief-agent-config-card", "chief-memory-card"] },
  { section: "workspaces", controls: ["metadata-generation-settings"] },
  { section: "tools", controls: ["idle-runtime-cleanup-switch"] },
  { section: "agent-profiles", controls: ["agent-profiles-add-button", "agent-profiles-card"] },
  { section: "devices", controls: ["host-page-network-card"] },
  { section: "terminals", controls: ["terminal-default-shell-card"] },
] as const) {
  test(`recovers ${section} settings without exposing defaults on failure`, async ({ page }) => {
    const fault = await interceptConfig(page, true);
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openHostSection(page, getServerId(), section);
    const alert = page.getByTestId("daemon-config-load-error");
    await expect(alert).toBeVisible();
    for (const id of controls) await expect(page.getByTestId(id)).toHaveCount(0);
    fault.failReads = false;
    await page.getByTestId("daemon-config-retry").click();
    await expect(alert).toHaveCount(0);
    for (const id of controls) await expect(page.getByTestId(id)).toBeVisible();
  });
}

for (const cached of [false, true]) {
  test(`recovers a failed configuration read with cached settings ${cached}`, async ({ page }) => {
    const controls = await interceptConfig(page, !cached);
    await openLifecycleSettings(page);
    const toggle = page.getByTestId("daemon-lifecycle-start-at-login");
    if (cached) {
      await expect(toggle).toBeVisible();
      controls.failReads = true;
      if (!controls.disconnect) throw new Error("The daemon connection was not established");
      await controls.disconnect();
    }

    const alert = page.getByTestId("daemon-config-load-error");
    await expect(alert).toContainText("Unable to load these settings");
    await expect(alert).toContainText("Check the host connection and try again");
    await expect(alert).not.toContainText("get_daemon_config_response");
    if (cached) await expect(toggle).toBeVisible();

    const retry = page.getByTestId("daemon-config-retry");
    controls.holdReads = true;
    await retry.click();
    if (cached) {
      await expect(retry).toBeDisabled();
      await expect(retry).toHaveText("Retrying...");
    } else {
      await expect(page.getByTestId("daemon-config-loading")).toBeVisible();
    }
    await expect.poll(() => typeof controls.releaseResponse).toBe("function");
    if (!controls.releaseResponse) throw new Error("The retry response did not arrive");
    controls.releaseResponse();
    await expect(retry).toBeEnabled();
    await expect(alert).toBeVisible();

    controls.holdReads = false;
    controls.failReads = false;
    await retry.click();
    await expect(alert).toHaveCount(0);
    await expect(toggle).toBeVisible();
    await expect(page.getByTestId("daemon-lifecycle-auto-check")).toBeVisible();
  });
}
