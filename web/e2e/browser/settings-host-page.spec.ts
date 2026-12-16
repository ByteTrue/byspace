import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { getE2EDaemonPort, wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { TEST_HOST_LABEL } from "../support/helpers/daemon-registry";
import { getServerId } from "../support/helpers/server-id";
import {
  expectSettingsHeader,
  openDeviceHostSettings,
  openSettingsHost,
  openHostSection,
  expectHostLabelDisplayed,
  clickEditHostLabel,
  expectHostLabelEditMode,
  expectHostConnectionsCard,
  expectHostActionCards,
  expectHostProvidersCard,
  openProviderDetail,
  leaveProviderDetail,
  expectRetiredSidebarSectionsAbsent,
  expectHostPageVisible,
  seedSavedSettingsHosts,
} from "../support/helpers/settings";
import { normalizeStoredHostProfile } from "@/types/host-connection";

async function readStoredConnectionPriority(page: Page) {
  const stored = await page.evaluate(() => localStorage.getItem("@byspace:daemon-registry"));
  const entries: unknown = JSON.parse(stored ?? "[]");
  const host = Array.isArray(entries) ? normalizeStoredHostProfile(entries[0]) : null;
  return {
    order: host?.connections.map((connection) => connection.id),
    preferredConnectionId: host?.preferredConnectionId,
  };
}

test.describe("Settings host page", () => {
  test("connections section shows the seeded connection endpoint", async ({ page }) => {
    const serverId = getServerId();
    const port = getE2EDaemonPort();

    await gotoAppShell(page);
    await openSettings(page);
    await openDeviceHostSettings(page, serverId);

    await expectHostLabelDisplayed(page);
    await expectHostConnectionsCard(page, port);
  });

  test("connections reorder by keyboard and persist their priority", async ({ page }) => {
    const serverId = getServerId();
    const port = getE2EDaemonPort();
    const firstEndpoint = `localhost:${port}`;
    const secondEndpoint = "192.0.2.1:6777";
    const secondId = `direct:${secondEndpoint}`;

    await seedSavedSettingsHosts(page, [
      {
        serverId,
        label: TEST_HOST_LABEL,
        endpoint: firstEndpoint,
        additionalEndpoints: [secondEndpoint],
      },
    ]);
    await page.reload();
    await openSettings(page);
    await openDeviceHostSettings(page, serverId);

    const card = page.getByTestId("host-page-connections-card");
    const rows = card.locator('[data-testid^="host-connection-"]');
    await expect(rows).toHaveCount(2);
    await expect(rows.nth(0)).toHaveAttribute(
      "data-testid",
      `host-connection-direct:${firstEndpoint}`,
    );

    const secondHandle = page.getByRole("button", {
      name: `Reorder TCP (${secondEndpoint})`,
      exact: true,
    });
    await secondHandle.focus();
    const announcements = page.getByRole("status");
    await page.keyboard.press("Space");
    await expect(secondHandle).toHaveAttribute("aria-pressed", "true");
    await expect(announcements).toContainText(`droppable area ${secondId}`);
    // @dnd-kit KeyboardSensor defers attaching its keydown listener via setTimeout on drag start.
    await expect(async () => {
      const status = (await announcements.textContent()) ?? "";
      if (!status.includes(`droppable area direct:${firstEndpoint}`)) {
        await page.keyboard.press("ArrowUp");
      }
      await expect(announcements).toContainText(`droppable area direct:${firstEndpoint}`, {
        timeout: 1_000,
      });
    }).toPass({ timeout: 10_000 });
    await page.keyboard.press("Space");

    await expect(rows.nth(0)).toHaveAttribute("data-testid", `host-connection-${secondId}`);
    await expect
      .poll(() => readStoredConnectionPriority(page))
      .toEqual({
        order: [secondId, `direct:${firstEndpoint}`],
        preferredConnectionId: secondId,
      });
  });

  test("agents section shows the system prompt card", async ({ page }) => {
    const serverId = getServerId();

    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, serverId);

    await openHostSection(page, serverId, "tools");
    await expectSettingsHeader(page, "Tools & skills");
    await expect(page.getByTestId("host-page-append-system-prompt-edit")).toBeVisible();
  });

  test("a provider's Terminal tab exposes its agent hook switch", async ({ page }) => {
    const serverId = getServerId();

    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, serverId);
    await openHostSection(page, serverId, "providers");

    for (const [providerId, label] of [
      ["claude", "Claude"],
      ["codex", "Codex"],
      ["opencode", "OpenCode"],
      ["pi", "Pi"],
    ] as const) {
      await openProviderDetail(page, label);
      await expect(
        page.getByTestId(`provider-terminal-hooks-${providerId}-switch`),
      ).toHaveAttribute("aria-checked", "false");
      await leaveProviderDetail(page);
    }
  });

  test("providers section shows the providers card", async ({ page }) => {
    const serverId = getServerId();

    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, serverId);

    await expectHostProvidersCard(page, serverId);
    await expectSettingsHeader(page, "Providers");
  });

  test("host section shows the host label and restart/remove action cards", async ({ page }) => {
    const serverId = getServerId();

    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, serverId);

    await openHostSection(page, serverId, "daemon");
    await expectSettingsHeader(page, "Daemon");
    await expectHostActionCards(page, serverId);
    await expectHostLabelDisplayed(page);
  });

  test("a failed remote daemon update remains visible in the host UI", async ({
    page,
    outdatedDaemon,
  }) => {
    const gate = await installDaemonWebSocketGate(
      page,
      wsRoutePatternForPort(new URL(`ws://${outdatedDaemon.endpoint}`).port),
    );
    // Keep the real failure in flight while checking the progress state.
    gate.holdNextServerMessage("daemon.update.check_and_install.response");
    await seedSavedSettingsHosts(page, [outdatedDaemon]);
    await page.reload();
    await openSettings(page);
    await openSettingsHost(page, outdatedDaemon.serverId);
    await openHostSection(page, outdatedDaemon.serverId, "daemon");

    const updateButton = page.getByTestId("host-page-update-button");
    await updateButton.click();

    await expect(
      updateButton.filter({ hasText: /Checking|Downloading|Installing/ }),
    ).toBeDisabled();

    await gate.waitForHeldServerMessage("daemon.update.check_and_install.response");
    gate.releaseHeldServerMessage("daemon.update.check_and_install.response");
    const updateFailure = page.getByTestId("host-page-update-error");
    await expect(updateFailure).toBeVisible();
    await expect(updateFailure).toContainText("Update failed");
    await expect(updateFailure).toContainText("Failed to update the daemon:");
    await expect(updateButton).toBeEnabled();
  });

  test("clicking the label pencil reveals the inline editor", async ({ page }) => {
    const serverId = getServerId();

    await gotoAppShell(page);
    await openSettings(page);
    await openDeviceHostSettings(page, serverId);

    await expectHostLabelDisplayed(page);
    await clickEditHostLabel(page);
    await expectHostLabelEditMode(page, TEST_HOST_LABEL);
  });

  test("the daemon section shows the update card for the daemon it is connected to", async ({
    page,
  }) => {
    const serverId = getServerId();

    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, serverId);
    await openHostSection(page, serverId, "daemon");

    await expect(page.getByTestId("host-page-update-card")).toBeVisible();
    await expect(page.getByTestId("host-page-update-button")).toBeVisible();
  });

  test("settings sidebar exposes the flat App and Host section rows", async ({ page }) => {
    await gotoAppShell(page);
    await openSettings(page);

    await expectRetiredSidebarSectionsAbsent(page);
  });

  test("navigating to /settings/hosts/[serverId] redirects to the daemon section", async ({
    page,
  }) => {
    const serverId = getServerId();

    await gotoAppShell(page);
    await page.goto(`/settings/hosts/${encodeURIComponent(serverId)}`);

    await expectHostPageVisible(page, serverId);
    await expectSettingsHeader(page, "Daemon");
    await expectHostActionCards(page, serverId);
    await expectHostLabelDisplayed(page);
  });
});
