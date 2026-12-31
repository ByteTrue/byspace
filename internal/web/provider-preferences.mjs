import { expect } from "@playwright/test";
import { readFileSync } from "node:fs";
import path from "node:path";

export async function checkPreferences({ page, origin, home, ui, click, cli, noQuota, win }) {
  const shot = async (name) => {
    if (process.env.BYSPACE_TEST_SHOTS)
      await page.screenshot({ path: path.join(process.env.BYSPACE_TEST_SHOTS, name + ".png") });
  };
  const host = readFileSync(path.join(home, "server-id"), "utf8").trim();
  const settings = async (section) => {
    await page.goto(origin + "/settings/general");
    await ui("settings-sidebar").waitFor();
    if (!(await ui("settings-host-section-" + section).isVisible()))
      await click("settings-host-" + host);
    await click("settings-host-section-" + section);
  };
  const label = (text) => page.getByText(text, { exact: true }).filter({ visible: true }).first();
  const counter = () =>
    noQuota ? 0 : readFileSync(path.join(home, "fixture-usage-count"), "utf8").length;
  const enabled = () => cli("daemon", "config", "get", "daemon.usage.enabled").value;
  const ready = noQuota ? label("No usage data") : label("1,234 left");
  const check = page.getByRole("switch", { name: "Check usage", exact: true }).first();
  try {
    await settings("usage");
    await expect(ready).toBeVisible({ timeout: 15000 });
    await click("usage-options-menu");
    await ui("usage-options-fields").waitFor();
    await shot("options");
    await expect(check).toBeChecked();
    await expect(ui("usage-options-fields")).toContainText("on every device");
    await check.click();
    await expect.poll(enabled).toBe(false);
    await page.keyboard.press("Escape");
    await page.reload();
    await expect(page.getByText(/^Usage is off on /).first()).toBeVisible({ timeout: 15000 });
    await expect(ready).toBeHidden();
    const paused = counter();
    if (!noQuota) expect(paused).toBeGreaterThan(0);
    expect(() => cli("usage", "ls", "--refresh")).toThrow(/Usage is off on this host/);
    expect(counter()).toBe(paused);
    await shot("off");
    await page.setViewportSize({ width: 390, height: 844 });
    await click("usage-options-menu");
    await expect(check).not.toBeChecked();
    await shot("narrow");
    await page.keyboard.press("Escape");
    await expect(ui("usage-options-surface-backdrop")).toBeHidden();
    await expect(check).toBeHidden();
    await shot("dismissed");
    console.log("PASS narrow Usage Options Escape dismissal");
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.getByRole("button", { name: "Turn on", exact: true }).first().click();
    await expect.poll(enabled).toBe(true);
    await page.reload();
    await expect(ready).toBeVisible({ timeout: 15000 });
    if (!noQuota) {
      cli("usage", "ls", "--refresh");
      expect(counter()).toBeGreaterThan(paused);
      expect(cli("daemon", "config", "get", "daemon.usage.sources").value).toEqual([
        "codex",
        "openrouter-host",
      ]);
    } else expect(cli("usage", "ls")).toEqual([]);
    await shot("restored");
    console.log("PASS host Check usage off, reload, CLI refresh blocked, restored", {
      noQuota,
      paused,
      after: counter(),
    });
    await settings("providers");
    const ids = ["claude", "codex", "copilot", "opencode", "pi", "omp"];
    for (const id of ids) await ui("provider-row-" + id).waitFor();
    const order = async () => {
      const coords = await Promise.all(
        ids.map(async (id) => [id, (await ui("provider-row-" + id).boundingBox())?.y]),
      );
      return coords.sort((a, b) => a[1] - b[1]).map((r) => r[0]);
    };
    await expect.poll(order).toEqual(ids);
    await shot("providers");
    await click("provider-row-codex");
    await click("provider-menu");
    await expect(ui("provider-docs")).toBeVisible();
    await ui("provider-docs").hover();
    await shot("docs");
    await page.keyboard.press("Escape");
    console.log("PASS manifest display order and Codex Docs visible without following link");
    await settings("providers");
    await click("provider-row-pi");
    await ui("provider-installation").waitFor();
    if (!noQuota && win) {
      await expect(ui("provider-installation-version")).toHaveText("1.23.45-fixture");
      console.log("PASS Windows Pi version from synthetic npm metadata");
    } else {
      await expect(ui("provider-installation-version")).toBeHidden();
      console.log("PASS no invented version without installation");
    }
    await shot("pi");
  } catch (err) {
    await shot("failure");
    console.log((await page.locator("body").innerText()).slice(-540));
    throw err;
  }
}
