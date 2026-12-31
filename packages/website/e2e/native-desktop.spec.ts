import { expect, test } from "./fixtures";

for (const path of [
  "/download",
  "/download?channel=nightly",
  "/download#native",
  "/zh-CN/download",
]) {
  test(`only local build instructions are offered at ${path}`, async ({ page }) => {
    await page.goto(path);
    const main = page.getByRole("main");
    await expect(main.getByRole("heading", { level: 1 })).toContainText("BySpace");
    await expect(main.locator('a[href$="/docs/installation"]')).toHaveAttribute(
      "href",
      path.startsWith("/zh-CN") ? "/zh-CN/docs/installation" : "/docs/installation",
    );
    await expect(main.locator('a[href*="/releases/"]')).toHaveCount(0);
  });
}
