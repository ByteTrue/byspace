import { expect, test } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { expectComposerDraft, fillComposerDraft } from "../support/helpers/composer";
import {
  openCompactSettings,
  openSettingsSection,
  goBackInSettings,
  closeCompactSettings,
} from "../support/helpers/settings";

test("all conversation widths fit a compact screen", async ({ page }, testInfo) => {
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "compact-width-",
    title: "Conversation width",
    initialPrompt:
      "Please wrap this conversation on a narrow screen. ".repeat(5) +
      "emit 1 coalesced agent stream updates",
  });
  try {
    await openAgentRoute(page, agent);
    const route = new URL(page.url()).pathname;
    const chat = page.getByTestId("agent-chat-scroll");
    await expect(chat.getByTestId("user-message")).toBeVisible();
    await fillComposerDraft(page, "Keep this draft");
    const group = page.getByRole("radiogroup", { name: "Content width" });
    for (const name of ["Wide", "Full", "Default"]) {
      await openCompactSettings(page, route);
      await openSettingsSection(page, "appearance");
      const option = group.getByRole("radio", { name, exact: true });
      await option.click();
      await expect(option).toBeChecked();
      await expect(group).toBeInViewport({
        ratio: 1,
      });
      await page.screenshot({ path: testInfo.outputPath("settings-" + name + ".png") });
      await goBackInSettings(page);
      await closeCompactSettings(page);
      await expectComposerDraft(page, "Keep this draft");
      await expect(page.getByTestId("message-input-root")).toBeInViewport({ ratio: 1 });
      for (const area of [page.locator("html"), chat]) {
        expect(await area.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
      }
      await page.screenshot({ path: testInfo.outputPath(name + ".png") });
    }
  } finally {
    await agent.cleanup();
  }
});
