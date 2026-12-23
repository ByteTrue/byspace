import { expect, test } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { getServerId } from "../support/helpers/server-id";
import { openSettingsHost, openSettingsHostSection } from "../support/helpers/settings";

// Prepared for an authorized browser run against the harness's isolated worker.
// No provider configuration, credentials, native CLI or account request is needed.
for (const source of [
  {
    id: "copilot",
    explanation:
      "Copilot account quota is available through its SDK, which is not attached here. ACP session tokens and cost are not account quota.",
  },
  {
    id: "cursor",
    explanation:
      "No Cursor account quota reader is attached. ACP session tokens and cost do not report plan usage, balances, or billing-cycle resets.",
  },
]) {
  test(`${source.id} account integration boundary is explicit`, async ({ page }, testInfo) => {
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    const card = page.getByTestId(`usage-source-${source.id}`);
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await card.scrollIntoViewIfNeeded();
      await expect(card).toContainText("Not supported");
      await expect(card.getByText(source.explanation, { exact: true })).toBeVisible();
      await expect(card.getByRole("button", { name: "Refresh usage", exact: true })).toHaveCount(0);
      await expect(card.getByText("0%", { exact: true })).toHaveCount(0);
      await expect(card.getByText("Tier", { exact: true })).toHaveCount(0);
      await card.screenshot({
        path: testInfo.outputPath(`${source.id}-${width}-account-boundary.png`),
      });
    }
  });
}
