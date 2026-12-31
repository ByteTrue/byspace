import { expect } from "@playwright/test";
import { mkdirSync } from "node:fs";
import path from "node:path";

export async function reviewFilter({ page, origin, ui, click, sandbox, cli, firstId, shots }) {
  const second = path.join(sandbox, "Second Notes");
  mkdirSync(second);
  await page.goto(origin);
  await click("sidebar-add-project");
  await ui("add-project-flow-input").fill(second.slice(0, -3));
  // The folder name also appears inside the search sheet before the project opens.
  await click("add-project-flow-folder-" + encodeURIComponent(second));
  await click("add-project-flow-submit");
  await expect(ui("add-project-flow-input")).toBeHidden();
  const picker = ui("new-workspace-project-picker-trigger");
  await picker.waitFor();
  if (!(await picker.innerText()).includes("Second Notes")) {
    await picker.click();
    await page
      .getByTestId(/^new-workspace-project-picker-option-/)
      .filter({ hasText: "Second Notes" })
      .first()
      .click();
  }
  await expect(picker).toContainText("Second Notes");
  for (const id of [
    "new-workspace-launch-trigger",
    "new-workspace-launch-option-blank",
    "new-workspace-launch-submit",
  ])
    await click(id);
  const row = (id) =>
    page.locator('[data-testid^="sidebar-workspace-row-"][data-testid$=":' + id + '"]');
  await expect.poll(() => cli("workspace", "ls").entries.length).toBe(2);
  const beta = row(cli("workspace", "ls").entries.find((e) => e.id !== firstId).id);
  const alpha = row(firstId);
  await expect(alpha).toBeVisible();
  await expect(beta).toBeVisible();
  const open = async (branch) => {
    await click("sidebar-display-preferences-menu");
    await click("sidebar-display-" + branch);
  };
  const close = async () => {
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("sidebar-display-preferences-content")).toHaveCount(0);
  };
  const filtered = async () => {
    await expect(alpha).toBeVisible({ timeout: 15000 });
    await expect(beta).toHaveCount(0);
  };
  await open("project-filter");
  await page
    .getByTestId(/^sidebar-project-filter-/)
    .filter({ hasText: "Local Notes" })
    .first()
    .click();
  await close();
  await filtered();
  await open("grouping");
  await click("sidebar-grouping-status");
  await close();
  await filtered();
  await page.reload();
  await filtered();
  if (shots) await page.screenshot({ path: path.join(shots, "review-filter.png") });
  await open("project-filter");
  await click("sidebar-project-filter-all");
  await close();
  await expect(alpha).toBeVisible();
  await expect(beta).toBeVisible();
  console.log("PASS renamed project filter across status grouping, reload and reset");
}
