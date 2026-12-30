import type { Locator } from "@playwright/test";
import { expect, test } from "../support/fixtures";
import { getServerId } from "../support/helpers/server-id";
import { gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  goBackInSettings,
  openCompactSettings,
  openSettingsHostSection,
  openSettingsSection,
} from "../support/helpers/settings";

// Text locators also match the hidden lines of a clamped paragraph.
async function expectReadable(description: Locator, control: Locator) {
  await expect(description).toBeVisible();
  await expect(control).toBeInViewport();
  const overflow = await description.evaluate((text) => ({
    horizontal: text.scrollWidth - text.clientWidth,
    vertical: text.scrollHeight - text.clientHeight,
  }));
  expect(overflow).toEqual({ horizontal: 0, vertical: 0 });
}

test("Chat and Tools & skills show the complete consequence beside each control", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "settings-explanations-" });
  try {
    await page.setViewportSize({ width: 390, height: 844 });
    await gotoWorkspace(page, workspace.workspaceId);
    await openCompactSettings(page, new URL(page.url()).pathname);
    await openSettingsSection(page, "chat");

    const send = page.getByRole("combobox", { name: /^Default send:/ });
    await expect(send).toBeVisible();
    const shortcut = page.getByText(/sending a message steers the active turn\./);
    await expectReadable(shortcut, send);
    // A short viewport can flip the menu above the trigger, over the shortcut.
    await page.setViewportSize({ width: 390, height: 340 });
    await page.addStyleTag({
      content:
        "[data-slot=item-description], [data-slot=item-title] { font-size: 18px !important }",
    });
    await send.tap();
    const options = page.getByRole("listbox");
    await expect(options).toBeVisible();
    const hintBottom = await shortcut.evaluate((text) => text.getBoundingClientRect().bottom);
    const menuTop = await options.evaluate((list) => list.getBoundingClientRect().top);
    expect(menuTop).toBeGreaterThanOrEqual(hintBottom);
    await page.getByRole("option", { name: "Queue", exact: true }).tap();
    await expectReadable(page.getByText(/sending a message adds it to the queue\.$/), send);
    await page.setViewportSize({ width: 390, height: 844 });
    await goBackInSettings(page);
    await openSettingsHostSection(page, getServerId(), "tools");
    const cleanup = page.getByTestId("idle-runtime-cleanup-switch");
    await expect(cleanup).toBeEnabled();
    await cleanup.scrollIntoViewIfNeeded();
    await expectReadable(page.getByText(/Chief sessions are always collected/), cleanup);
    const restart = page.getByTestId("host-page-restart-recovery-switch");
    await restart.scrollIntoViewIfNeeded();
    await expectReadable(page.getByText(/This can use provider credits/), restart);
    await expect(restart).toHaveAttribute("aria-checked", "false");
    await restart.tap();
    try {
      await page.getByTestId("host-page-restart-recovery-edit").tap();
      const prompt = page.getByTestId("host-page-restart-recovery-prompt-input");
      await prompt.fill("Discard this draft");
      await page.getByRole("button", { name: "Cancel", exact: true }).tap();
      await page.getByTestId("host-page-restart-recovery-edit").tap();
      await expect(prompt).toHaveValue("Resume working.");
      await page.getByRole("button", { name: "Cancel", exact: true }).tap();
    } finally {
      await restart.tap();
      await expect(restart).toHaveAttribute("aria-checked", "false");
    }
  } finally {
    await workspace.cleanup();
  }
});

for (const [width, height, rootSize] of [
  [390, 340, 24],
  [640, 320, 22],
]) {
  test(`Default send keeps the shortcut clear at ${width}×${height} with ${rootSize}px text`, async ({
    page,
  }) => {
    const workspace = await seedWorkspace({ repoPrefix: "send-menu-" });
    try {
      await page.setViewportSize({ width: 390, height: 844 });
      await gotoWorkspace(page, workspace.workspaceId);
      await openCompactSettings(page, new URL(page.url()).pathname);
      await openSettingsSection(page, "chat");
      const send = page.getByRole("combobox", { name: /^Default send:/ });
      const shortcut = page.getByText(/sending a message steers the active turn\./);
      await expect(send).toBeVisible();
      await page.setViewportSize({ width, height });
      await page.addStyleTag({
        content: `html { font-size: ${rootSize}px !important }
        [data-slot=item-description], [data-slot=item-title] { font-size: 18px !important }`,
      });
      await send.tap();
      const menu = page.getByRole("listbox");
      await expect(menu).toBeVisible();
      await expect
        .poll(async () => {
          const hint = await shortcut.boundingBox();
          const list = await menu.boundingBox();
          return (
            !!hint &&
            !!list &&
            hint.y >= 0 &&
            list.y >= hint.y + hint.height &&
            list.y + list.height <= height
          );
        })
        .toBe(true);
      await expect(menu.getByRole("option")).toHaveCount(3);
      await page.getByRole("option", { name: "Queue", exact: true }).tap();
      await expectReadable(page.getByText(/sending a message adds it to the queue\.$/), send);
    } finally {
      await workspace.cleanup();
    }
  });
}
