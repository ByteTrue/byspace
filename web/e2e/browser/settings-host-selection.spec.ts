import { buildSettingsHostSectionRoute } from "@/utils/host-routes";
import { expectComposerDraft, fillComposerDraft } from "../support/helpers/composer";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { getServerId } from "../support/helpers/server-id";
import { expect, test } from "../support/fixtures";
import { openSettings } from "../support/helpers/app";
import { getE2EDaemonPort, wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import {
  addDirectHostFromSettings,
  openCompactSettings,
  openSettingsSection,
  expectSettingsHostPickerLabel,
  selectSettingsHost,
  seedSavedSettingsHosts,
  goBackInSettings,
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

  for (const width of [1440, 390]) {
    test(`Devices follows the picker through General and Back at ${width}px`, async ({ page }) => {
      const workspace = await seedWorkspace({ repoPrefix: "settings-visit-" });
      const remote = await startIsolatedHostDaemon("settings-visit-b");
      try {
        const { workspaceId, connection } = workspace;
        const { terminal } = await connection.terminal.createTerminal(
          workspace.repoPath,
          "visit-shell",
          undefined,
          { workspaceId },
        );
        if (!terminal) throw new Error("Expected a running terminal in the originating Workspace");
        await seedSavedSettingsHosts(page, [
          { serverId: getServerId(), label: "Host A", endpoint: `127.0.0.1:${getE2EDaemonPort()}` },
          { serverId: remote.serverId, label: "Host B", endpoint: `127.0.0.1:${remote.port}` },
        ]);
        await gotoWorkspace(page, workspaceId);
        await clickNewChat(page);
        await fillComposerDraft(page, "Unsent before Settings");
        const workspaceUrl = page.url();
        const compact = width === 390;
        await page.setViewportSize({ width, height: compact ? 844 : 900 });
        const enter = () =>
          compact ? openCompactSettings(page, new URL(workspaceUrl).pathname) : openSettings(page);
        await enter();
        const start = page.url();
        await expect(page.getByTestId(/^settings-host-section-/)).toHaveText([
          "Providers",
          "Agent profiles",
          "Tools & skills",
          "MCP Hub",
          "Chief",
          "Projects",
          "Workspaces",
          "Terminals",
          "Devices",
          "MCP Server",
          "Daemon",
          "Relay",
        ]);
        await selectSettingsHost(page, remote.serverId);
        await expect(page).toHaveURL(start);
        await openSettingsHostSection(page, remote.serverId, "devices");
        if (compact) await goBackInSettings(page);
        await openSettingsSection(page, "general");
        await page.getByRole("combobox", { name: "System", exact: true }).click();
        await page.getByRole("option", { name: /Simplified Chinese/ }).click();
        await page.getByRole("combobox", { name: "简体中文", exact: true }).click();
        await page.getByRole("option", { name: "English - 英语", exact: true }).click();
        if (compact) await goBackInSettings(page);
        await expectSettingsHostPickerLabel(page, "Host B");
        await openSettingsHostSection(page, remote.serverId, "devices");
        if (compact) {
          await goBackInSettings(page);
          await goBackInSettings(page);
        } else {
          await expect(page.getByTestId("settings-host-section-devices")).toHaveAttribute(
            "aria-current",
            "page",
          );
          await clickSettingsBackToWorkspace(page);
        }
        await expect(page).toHaveURL(workspaceUrl);
        await expectComposerDraft(page, "Unsent before Settings");
        const { terminals } = await connection.terminal.listTerminals(undefined, undefined, {
          workspaceId,
        });
        expect(terminals.map((item) => item.id)).toContain(terminal.id);
        await enter();
        await expectSettingsHostPickerLabel(page, "Host A");
      } finally {
        await remote.close();
        await workspace.cleanup();
      }
    });
  }

  test("a retained Provider list does not replace a newer picker choice", async ({ page }) => {
    const remote = await startIsolatedHostDaemon("settings-history-b");
    try {
      const local = getServerId();
      await seedSavedSettingsHosts(page, [
        { serverId: local, label: "Host A", endpoint: `127.0.0.1:${getE2EDaemonPort()}` },
        { serverId: remote.serverId, label: "Host B", endpoint: `127.0.0.1:${remote.port}` },
      ]);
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
