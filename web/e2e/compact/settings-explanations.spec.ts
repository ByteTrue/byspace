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
    const shortcut = page.getByText(/Command\/Ctrl\+Enter queues\./);
    await expectReadable(shortcut, send);
    await send.tap();
    const options = page.getByRole("listbox");
    await expect(options).toBeVisible();
    const hint = await shortcut.boundingBox();
    const menu = await options.boundingBox();
    if (!hint || !menu) throw new Error("Expected both the shortcut and its options");
    expect(menu.y).toBeGreaterThanOrEqual(hint.y + hint.height);
    await page.getByRole("option", { name: "Queue", exact: true }).tap();
    await expectReadable(page.getByText(/Enter queues\./), send);
    await goBackInSettings(page);
    await openSettingsHostSection(page, getServerId(), "tools");
    const cleanup = page.getByTestId("idle-runtime-cleanup-switch");
    await expect(cleanup).toBeEnabled();
    await cleanup.scrollIntoViewIfNeeded();
    await expectReadable(page.getByText(/Chief sessions are always collected/), cleanup);
  } finally {
    await workspace.cleanup();
  }
});
