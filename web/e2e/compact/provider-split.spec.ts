import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { getServerId } from "../support/helpers/server-id";

test("Back from a provider on a phone returns to the list", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await gotoAppShell(page);
  const providers = `/settings/hosts/${getServerId()}/providers`;
  await page.goto(providers);
  await page.getByTestId("provider-row-codex").click();
  await expect(page.getByTestId("provider-detail-codex")).toBeVisible();
  await expect(page.getByTestId("provider-list")).toBeHidden();
  await page.getByRole("button", { name: "Back", exact: true }).click();
  await expect(page).toHaveURL(providers);
  await expect(page.getByTestId("provider-row-codex")).toBeVisible();
  await expect(page.getByTestId("provider-detail-codex")).toBeHidden();
});
