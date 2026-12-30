import { mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { configureWorkerProviders } from "../support/helpers/worker-provider-config";
import { buildSeededHost } from "../support/helpers/daemon-registry";
import { seedSavedSettingsHosts } from "../support/helpers/settings";

test("inline changes stay on this Host and survive a restart", async ({ page, browser }) => {
  const home = await mkdtemp(path.join(tmpdir(), "provider-order-"));
  await configureWorkerProviders(home);
  const host = await startIsolatedHostDaemon("provider-order", {
    byspaceHome: home,
    mutableRelay: { enabled: false },
  });
  const route = `/settings/hosts/${host.serverId}/providers`;
  const address = {
    serverId: host.serverId,
    label: "Provider order",
    endpoint: `127.0.0.1:${host.port}`,
  };
  try {
    await seedSavedSettingsHosts(page, [address]);
    await page.goto(route);
    await expect(page.getByTestId("provider-row-claude")).toBeVisible();
    const rows = page.getByTestId("provider-list").getByRole("listitem");
    await expect(rows.first()).toContainText("Claude");
    const move = page.getByRole("button", { name: "Move Codex up" });
    await expect(move).toBeVisible();
    const file = path.join(home, "config.json");
    const accepted = await readFile(file);
    await writeFile(file, "{");
    try {
      await move.focus();
      await move.press("Enter");
      await expect(page.getByTestId("provider-write-error")).toHaveRole("alert");
      await expect(rows.first()).toContainText("Claude");
      await expect(move).toBeFocused();
    } finally {
      await writeFile(file, accepted);
    }
    await move.focus();
    await move.press("Enter");
    await expect(rows.first()).toContainText("Codex");
    await expect(move).toBeFocused();
    await expect(page).toHaveURL(route);
    const toggle = page.getByTestId("provider-toggle-claude");
    await expect(toggle).toBeVisible();
    await expect(toggle).not.toBeChecked();
    await toggle.click();
    await expect(toggle).toBeChecked();
    await expect(toggle).toBeFocused();
    await expect(page).toHaveURL(route);
    await host.restart();
    const second = await browser.newPage({ baseURL: new URL(page.url()).origin });
    try {
      await second.addInitScript(
        (target) => {
          localStorage.setItem("@byspace:e2e", "1");
          localStorage.setItem("@byspace:daemon-registry", JSON.stringify([target]));
        },
        buildSeededHost({ ...address, nowIso: new Date().toISOString() }),
      );
      await second.goto(route);
      await expect(second.getByTestId("provider-toggle-codex")).toBeVisible();
      await expect(second.getByTestId("provider-list").getByRole("listitem").first()).toContainText(
        "Codex",
      );
      await expect(second.getByTestId("provider-toggle-codex")).not.toBeChecked();
      await expect(second.getByTestId("provider-toggle-claude")).toBeChecked();
    } finally {
      await second.close();
    }
  } finally {
    await host.close();
  }
});
