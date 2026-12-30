import { expect, type Page } from "@playwright/test";
import { openSettings } from "./app";
import { expectComposerDraft, fillComposerDraft } from "./composer";
import { getE2EDaemonPort } from "./daemon-port";
import { startIsolatedHostDaemon, type IsolatedHostDaemon } from "./isolated-host-daemon";
import { clickNewChat, gotoWorkspace } from "./launcher";
import { seedWorkspace } from "./seed-connection";
import { getServerId } from "./server-id";
import {
  clickSettingsBackToWorkspace,
  openSettingsHostSection,
  openCompactSettings,
  openSettingsSection,
  expectSettingsHostPickerLabel,
  selectSettingsHost,
  seedSavedSettingsHosts,
  goBackInSettings,
} from "./settings";

export async function seedVisitHosts(page: Page, remote: IsolatedHostDaemon) {
  await seedSavedSettingsHosts(page, [
    { serverId: getServerId(), label: "Host A", endpoint: `127.0.0.1:${getE2EDaemonPort()}` },
    { serverId: remote.serverId, label: "Host B", endpoint: `127.0.0.1:${remote.port}` },
  ]);
}

export async function checkSettingsVisit(page: Page, layout: "desktop" | "compact") {
  const compact = layout === "compact";
  const workspace = await seedWorkspace({ repoPrefix: "settings-visit-" });
  let remote: IsolatedHostDaemon | undefined;
  try {
    remote = await startIsolatedHostDaemon("settings-visit-b");
    const { workspaceId, connection } = workspace;
    const { terminal } = await connection.terminal.createTerminal(
      workspace.repoPath,
      "visit-shell",
      undefined,
      { workspaceId },
    );
    if (!terminal) throw new Error("Expected a running terminal in the originating Workspace");
    await seedVisitHosts(page, remote);
    await page.setViewportSize({ width: 1440, height: 900 });
    await gotoWorkspace(page, workspaceId);
    await clickNewChat(page);
    await fillComposerDraft(page, "Unsent before Settings");
    const workspaceUrl = page.url();
    if (compact) await page.setViewportSize({ width: 390, height: 844 });
    async function enter() {
      if (compact) return openCompactSettings(page, new URL(workspaceUrl).pathname);
      await openSettings(page);
    }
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
      "Usage",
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
    await Promise.all([remote?.close(), workspace.cleanup()]);
  }
}
