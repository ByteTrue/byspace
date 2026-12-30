import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { seedSavedSettingsHosts } from "../support/helpers/settings";

test("Settings keeps damaged Host configuration private and retries after repair", async ({
  page,
}) => {
  const host = await startIsolatedHostDaemon("srv_damaged_config");
  try {
    const file = path.join(host.byspaceHome, "config.json");
    const original = await readFile(file);
    await writeFile(file, '{"daemon":{"auth":"private-marker"');
    await seedSavedSettingsHosts(page, [
      { serverId: host.serverId, label: "Fixture", endpoint: `127.0.0.1:${host.port}` },
    ]);
    await page.goto(`/settings/hosts/${host.serverId}/daemon`);
    const alert = page.getByTestId("daemon-config-load-error");
    const toggle = page.getByTestId("daemon-lifecycle-start-at-login");
    await expect(alert).toContainText("config.json");
    await expect(alert).not.toContainText("private-marker");
    await expect(toggle).toHaveCount(0);
    await writeFile(file, original);
    await page.getByTestId("daemon-config-retry").click();
    await expect(toggle).toBeVisible();
    await expect(alert).toHaveCount(0);
  } finally {
    await host.close();
  }
});
