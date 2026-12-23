import { expect, test } from "../support/fixtures";
import { buildSeededHost } from "../support/helpers/daemon-registry";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { openSettings } from "../support/helpers/app";
import { openSettingsHost, openHostSection } from "../support/helpers/settings";

const DAEMON_PASSWORD = "{{SECRET_43k2m8vq}}";

test("password login enrolls this browser as a device credential shown on Devices", async ({
  page,
}) => {
  const daemon = await startIsolatedHostDaemon("device-auth", {
    environment: { BYSPACE_PASSWORD: DAEMON_PASSWORD },
  });
  try {
    const host = buildSeededHost({
      serverId: daemon.serverId,
      endpoint: `127.0.0.1:${daemon.port}`,
      label: "Device Auth Host",
      nowIso: new Date().toISOString(),
    });
    await page.goto("/");
    await page.evaluate((seededHost) => {
      const nonce = window.localStorage.getItem("@byspace:e2e-seed-nonce");
      if (!nonce)
        throw new Error("Expected the e2e seed nonce before replacing the host registry.");
      window.localStorage.setItem("@byspace:daemon-registry", JSON.stringify([seededHost]));
      window.localStorage.setItem("@byspace:e2e-disable-default-seed-once", nonce);
    }, host);
    await page.reload();

    await expect(page.getByTestId("host-refusal-sheet")).toBeVisible({ timeout: 30_000 });
    await page.getByTestId("host-refusal-password-input").fill(DAEMON_PASSWORD);
    await page.getByTestId("host-refusal-primary").click();
    await expect(page.getByTestId("host-refusal-sheet")).toHaveCount(0, { timeout: 15_000 });
    await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });

    await openSettings(page);
    await openSettingsHost(page, daemon.serverId);
    await openHostSection(page, daemon.serverId, "devices");

    const ownerCard = page.getByTestId("devices-account-owner");
    await expect(ownerCard).toBeVisible({ timeout: 15_000 });
    const deviceRow = page.locator('[data-testid^="devices-device-"]').first();
    await expect(deviceRow).toBeVisible();
    await expect(deviceRow).toContainText("This device");
    await expect(deviceRow.locator('button[data-testid^="devices-revoke-device-"]')).toHaveCount(0);
  } finally {
    await daemon.close();
  }
});
