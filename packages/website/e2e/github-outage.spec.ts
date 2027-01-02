import { expect, test } from "./fixtures";
import { startWebsiteDuringGitHubOutage } from "./github-outage";

test("visitors can still find local build instructions while GitHub refuses requests", async ({
  page,
}) => {
  const website = await startWebsiteDuringGitHubOutage();
  try {
    const response = await page.goto(`${website.origin}/download`);
    expect(response?.status()).toBe(200);
    await expect(
      page.getByRole("main").getByRole("link", { name: "Read the build instructions" }),
    ).toHaveAttribute("href", "/docs/installation");

    await test.step("other pages render too", async () => {
      const agentsResponse = await page.goto(`${website.origin}/agents`);

      expect(agentsResponse?.status()).toBe(200);
      await expect(page.getByRole("heading", { level: 1, name: "Supported agents" })).toBeVisible();
    });
  } finally {
    await website.stop();
  }
});
