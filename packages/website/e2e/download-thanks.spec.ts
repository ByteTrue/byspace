import { expect, test, waitForHydration } from "./fixtures";

for (const file of [
  "https://github.com/getpaseo/paseo/releases/download/v1/Paseo.dmg",
  "https://github.com/ByteTrue/byspace/releases/download/v1/unverified.exe",
  "https://example.invalid/file",
  "not a URL",
  "",
]) {
  test(`legacy thanks link never starts a download for ${file}`, async ({ page }) => {
    const requests: string[] = [];
    await page.route("**/releases/download/**", (route) => {
      requests.push(route.request().url());
      return route.abort();
    });
    await page.goto("/download/thanks?file=" + encodeURIComponent(file));
    await waitForHydration(page);
    await expect(page.getByRole("main")).toContainText("No public installer");
    await expect(page.getByRole("main").getByRole("link")).toHaveCount(2);
    expect(requests).toEqual([]);
  });
}
