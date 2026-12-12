import { expect, test } from "../support/fixtures";
import { gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";

for (const width of [390, 700]) {
  test(`compact Explorer spans ${width}px and preserves Files when reopened`, async ({ page }) => {
    const workspace = await seedWorkspace({ repoPrefix: "compact-explorer-width-" });
    try {
      await page.setViewportSize({ width, height: 844 });
      await gotoWorkspace(page, workspace.workspaceId);
      await page.getByTestId("workspace-explorer-toggle").click();
      const explorer = page.getByTestId("compact-explorer-sidebar");
      await expect(explorer).toBeVisible();
      await expect(async () => {
        const box = await explorer.boundingBox();
        expect(box!.width).toBeCloseTo(width, 0);
        expect(box!.x).toBeCloseTo(0, 0);
      }).toPass();
      await explorer.getByTestId("explorer-tab-files").click();
      await expect(explorer.getByTestId("file-explorer-tree-scroll")).toBeVisible();
      await explorer.getByTestId("explorer-close").click();
      await expect(explorer).toBeHidden();
      await page.getByTestId("workspace-explorer-toggle").click();
      await expect(explorer.getByTestId("explorer-tab-files")).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      await explorer
        .getByTestId("file-explorer-tree-scroll")
        .getByText("README.md", { exact: true })
        .click();
      await expect(explorer).toBeHidden();
      await expect(page.getByTestId("workspace-tab-switcher-trigger")).toBeVisible();
    } finally {
      await workspace.cleanup();
    }
  });
}

test("compact non-git Explorer coerces Changes to Files", async ({ page }) => {
  const git = await seedWorkspace({ repoPrefix: "compact-explorer-git-" });
  const plain = await seedWorkspace({ repoPrefix: "compact-explorer-plain-", git: false });
  try {
    await page.setViewportSize({ width: 390, height: 844 });
    await gotoWorkspace(page, git.workspaceId);
    await page.getByTestId("workspace-explorer-toggle").click();
    await page.getByTestId("explorer-tab-changes").click();
    await page.getByTestId("explorer-close").click();
    await expect(page.getByTestId("compact-explorer-sidebar")).toBeHidden();
    await gotoWorkspace(page, plain.workspaceId);
    await page.getByTestId("workspace-explorer-toggle").click();
    const explorer = page.getByTestId("compact-explorer-sidebar");
    await expect(explorer.getByTestId("explorer-tab-files")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await expect(explorer.getByTestId("explorer-tab-changes")).toHaveCount(0);
    await expect(explorer.getByTestId("explorer-tab-pr")).toHaveCount(0);
  } finally {
    await plain.cleanup();
    await git.cleanup();
  }
});
