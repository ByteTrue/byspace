import { buildSettingsHostSectionRoute } from "@/utils/host-routes";
import { checkSettingsVisit, seedVisitHosts } from "../support/helpers/settings-visit";
import { getServerId } from "../support/helpers/server-id";
import { expect, test } from "../support/fixtures";
import { openSettings } from "../support/helpers/app";
import { getE2EDaemonPort, wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import {
  addDirectHostFromSettings,
  openSettingsSection,
  expectSettingsHostPickerLabel,
  selectSettingsHost,
  clickSettingsBackToWorkspace,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { switchWorkspaceViaSidebar } from "../support/helpers/workspace-ui";

test.describe("Settings host selection", () => {
  test.describe.configure({ timeout: 180_000 });

  test("entering Settings from a remote workspace selects that remote host", async ({ page }) => {
    const remoteDaemon = await startIsolatedHostDaemon("settings-host-selection-remote");
    const remoteWorkspace = await seedWorkspace({
      port: remoteDaemon.port,
      repoPrefix: "settings-host-selection-remote-workspace-",
    });

    try {
      // The default local profile remains in the registry, but its daemon is offline.
      await page.routeWebSocket(wsRoutePatternForPort(getE2EDaemonPort()), async (ws) => {
        await ws.close({ code: 1008, reason: "The local daemon is disconnected." });
      });

      await page.goto("/");
      await openSettings(page);
      await addDirectHostFromSettings(page, {
        host: "127.0.0.1",
        port: remoteDaemon.port,
      });

      await clickSettingsBackToWorkspace(page);
      await switchWorkspaceViaSidebar({
        page,
        serverId: remoteDaemon.serverId,
        workspaceId: remoteWorkspace.workspaceId,
      });

      await openSettings(page);

      await openSettingsHostSection(page, remoteDaemon.serverId, "devices");
    } finally {
      await remoteWorkspace.cleanup().catch(() => undefined);
      await remoteDaemon.close().catch(() => undefined);
    }
  });

  test("Devices follows the picker through General on the rail", async ({ page }) => {
    await checkSettingsVisit(page, "desktop");
  });

  test("a retained Provider list does not replace a newer picker choice", async ({ page }) => {
    const remote = await startIsolatedHostDaemon("settings-history-b");
    try {
      const local = getServerId();
      await seedVisitHosts(page, remote);
      await page.setViewportSize({ width: 390, height: 844 });
      const list = buildSettingsHostSectionRoute(local, "providers");
      await page.goto(list);
      await page.getByTestId("provider-row-claude").click();
      await expect(page.getByTestId("provider-detail-claude")).toBeVisible();
      await page.setViewportSize({ width: 1440, height: 900 });
      await selectSettingsHost(page, remote.serverId);
      await expect(page).toHaveURL(buildSettingsHostSectionRoute(remote.serverId, "providers"));
      await expect(page.getByTestId("provider-row-claude")).toBeVisible();
      await page.goBack();
      await expect(page).toHaveURL(list);
      await expectSettingsHostPickerLabel(page, "Host A");
      await openSettingsSection(page, "general");
      await expectSettingsHostPickerLabel(page, "Host B");
      await openSettingsHostSection(page, remote.serverId, "devices");
    } finally {
      await remote.close();
    }
  });
});
