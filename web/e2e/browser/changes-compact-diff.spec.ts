import { writeFile } from "node:fs/promises";
import path from "node:path";
import { test, expect } from "../support/fixtures";
import { buildHostWorkspaceRoute } from "../../src/utils/host-routes";
import { getServerId } from "../support/helpers/server-id";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { waitForWorkspaceTabsVisible } from "../support/helpers/workspace-tabs";

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

test("compact diff jumps to an adjacent file and returns focus to the floating action", async ({
  page,
}) => {
  test.setTimeout(180_000);
  const seed = await seedWorkspace({
    repoPrefix: "compact-jump-",
    repo: {
      files: [
        { path: "src/first.ts", content: "export const first = 0;\n" },
        { path: "src/second.ts", content: "export const second = 0;\n" },
      ],
    },
  });
  try {
    await Promise.all([
      writeFile(path.join(seed.repoPath, "src/first.ts"), "export const first = 1;\n"),
      writeFile(path.join(seed.repoPath, "src/second.ts"), "export const second = 2;\n"),
    ]);
    const route = buildHostWorkspaceRoute(getServerId(), seed.workspaceId);
    await page.goto(route, { waitUntil: "commit" });
    await waitForWorkspaceTabsVisible(page);
    await page.getByTestId("workspace-explorer-toggle").click();
    const diff = page.getByRole("dialog", { name: "Toggle Explorer sidebar" });
    await diff.getByRole("button", { name: "Changes", exact: true }).click();

    await expect(diff.getByTestId("diff-file-0-body")).toBeVisible();
    await expect(diff.getByRole("button", { name: "Next changed file" })).toHaveCount(0);
    const jump = diff.getByRole("button", { name: "Jump to file" });
    const sheet = page.getByRole("dialog", { name: "Jump to file" });
    const scroller = diff.getByTestId("git-diff-scroll");
    await jump.tap();
    await sheet.getByRole("button", { name: /second\.ts/ }).tap();
    await expect(sheet).toBeHidden();
    await expect(jump).toBeFocused();
    await expect.poll(() => scroller.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
    await expect(diff.getByTestId("diff-file-1")).toBeInViewport();

    await jump.tap();
    await sheet.getByRole("button", { name: /first\.ts/ }).tap();
    await expect(sheet).toBeHidden();
    await expect(jump).toBeFocused();
    await expect.poll(() => scroller.evaluate((element) => element.scrollTop)).toBe(0);
  } finally {
    await seed.cleanup();
  }
});
