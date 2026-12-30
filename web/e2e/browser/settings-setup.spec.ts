import { test, expect } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";

test.use({ e2eOnboardingCompleted: false });

test("first visit opens setup once and General reopens on Appearance", async ({ page }) => {
  await gotoAppShell(page);
  const guide = page.getByTestId("onboarding-modal");
  await expect(guide).toBeVisible({ timeout: 30000 });
  await guide.getByRole("button", { name: "Continue", exact: true }).click();
  await expect(guide.getByText("Your providers", { exact: true })).toBeVisible();
  await guide.getByRole("button", { name: "Skip setup", exact: true }).click();
  await expect(guide).toHaveCount(0);
  await page.reload();
  await openSettings(page);
  await expect(guide).toHaveCount(0);
  await page.getByRole("button", { name: "Show", exact: true }).click();
  await expect(guide.getByText("Welcome to BySpace", { exact: true })).toBeVisible();
  await guide.getByText("Dark", { exact: true }).click();
  await guide.getByRole("button", { name: "Skip setup", exact: true }).click();
  await page.reload();
  await expect(page.getByText("Language", { exact: true })).toBeVisible();
  await expect(page.locator("html")).toHaveClass(/dark/);
});
