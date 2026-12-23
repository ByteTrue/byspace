import { expect, test } from "../support/fixtures";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { preparePairingHost } from "../support/helpers/pair-device";

const DAEMON_PASSWORD = "browser-password-123";

test("manages the daemon password from Devices and warns on unprotected pairing offers", async ({
  page,
}) => {
  const daemon = await startIsolatedHostDaemon("daemon-password-management", {
    // Relay config makes the pairing offer available; no password is set yet so the offer warns.
    mutableRelay: { enabled: true, endpoint: "127.0.0.1:9" },
  });
  try {
    await preparePairingHost(page, daemon);

    const passwordRow = page.getByTestId("devices-password-row");
    await expect(passwordRow).toBeVisible();
    await expect(passwordRow).toContainText("Not set");

    const clientRows = page.locator('[data-testid^="devices-client-"]');
    await expect(clientRows.first()).toBeVisible();
    await expect(clientRows.first()).toContainText("This device");

    await page.getByTestId("host-page-pair-device-row").click();
    const modal = page.getByTestId("host-page-pair-device-card");
    await expect(modal.getByTestId("pairing-no-password-alert")).toBeVisible();
    await expect(modal.getByTestId("pairing-set-password-button")).toBeVisible();
    await modal.getByTestId("pairing-set-password-button").click();

    const form = page.getByTestId("daemon-password-form-set");
    await expect(form).toBeVisible();
    await page.getByTestId("daemon-password-new-input").fill("short");
    await page.getByTestId("daemon-password-confirm-input").fill("short");
    await page.getByTestId("daemon-password-submit-button").click();
    await expect(form).toContainText("Use at least 8 characters.");

    await page.getByTestId("daemon-password-new-input").fill(DAEMON_PASSWORD);
    await page.getByTestId("daemon-password-confirm-input").fill("other-password-123");
    await page.getByTestId("daemon-password-submit-button").click();
    await expect(form).toContainText("Passwords do not match.");

    await page.getByTestId("daemon-password-confirm-input").fill(DAEMON_PASSWORD);
    await page.getByTestId("daemon-password-submit-button").click();
    await expect(modal.getByTestId("pairing-password-protected-alert")).toBeVisible();

    await modal.getByRole("button", { name: "Close", exact: true }).click();
    await expect(modal).toHaveCount(0);
    await expect(passwordRow).toContainText("Set");

    await passwordRow.click();
    await expect(page.getByTestId("daemon-password-sheet")).toBeVisible();
    await expect(page.getByTestId("daemon-password-current-input")).toBeVisible();
    await expect(page.getByTestId("daemon-password-remove-trigger")).toBeVisible();
  } finally {
    await daemon.close();
  }
});
