import { expect } from "@playwright/test";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

export function seedSearch(root) {
  mkdirSync(path.join(root, "a-generated"));
  mkdirSync(path.join(root, "z docs"));
  writeFileSync(path.join(root, ".gitignore"), "a-generated/\n");
  for (let i = 0; i < 405; i++)
    writeFileSync(path.join(root, "a-generated", "needle-" + i + ".md"), "ignored\n");
  writeFileSync(path.join(root, "z docs", "needle.md"), "# First heading\n");
}

export async function reviewFiles({ page, ui, root, tab, shots }) {
  const shot = async (name) => {
    if (shots) await page.screenshot({ path: path.join(shots, "review-" + name + ".png") });
  };
  const panel = ui("working-diff-panel");
  await expect(ui("git-diff-canvas")).toBeVisible();
  const first = panel.getByTestId("diff-file-0-body");
  const second = panel.getByTestId("diff-file-1-body");
  const scroll = ui("git-diff-scroll");
  await expect(first).toBeInViewport();
  await expect(second).not.toBeInViewport();
  for (const file of ["second.txt", "audit.ts"]) {
    await ui("changes-tree-panel").getByText(file, { exact: true }).click();
    await expect(
      panel.locator('[data-diff-header-path="' + file + '"]').getByTestId(/^diff-file-\d+$/),
    ).toBeInViewport();
    if (file === "second.txt") {
      await expect(second).toBeInViewport();
      await expect.poll(() => scroll.evaluate((el) => el.scrollTop)).toBeGreaterThan(2000);
      await shot("jump");
    }
  }
  await expect(first).toBeInViewport();
  await expect.poll(() => scroll.evaluate((el) => el.scrollTop)).toBeLessThan(100);
  const bounds = await first.boundingBox();
  const height = await ui("git-diff-canvas").evaluate((el) =>
    Math.round(parseFloat(getComputedStyle(el).fontSize) * 1.5),
  );
  const x = bounds.x + 90,
    y = bounds.y + height * 2.5;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + 60, y + height * 2, { steps: 8 });
  await page.mouse.up();
  await shot("selection");
  // Only the synthetic diff panel, never the desktop or system clipboard.
  const screenshot = await panel.screenshot();
  await page.mouse.click(x + 20, y + height, { button: "right" });
  await expect(ui("diff-source-copy-selection")).toBeEnabled();
  await page.keyboard.press("Escape");
  await panel.getByTestId("diff-file-0-toggle").click();
  await expect(first).toBeHidden();
  await expect(second).toBeInViewport();
  await panel.getByTestId("diff-file-0-toggle").click();
  await expect(first).toBeInViewport();
  await shot("changes");
  console.log("PASS long Changes jump, return, multiline selection and independent collapse");
  await tab("files");
  await page.keyboard.press("ControlOrMeta+p");
  const input = ui("command-center-input");
  await input.fill("needle");
  const result = ui("command-center-file-row-z docs/needle.md");
  await expect(ui("command-center-file-search-loading")).toBeHidden();
  await expect(result).toBeVisible();
  await shot("query");
  await expect(result).toContainText("z docs");
  await expect(page.getByTestId(/^command-center-file-row-a-generated/)).toHaveCount(0);
  await input.fill("no-such-file.fixture");
  await expect(result).toBeHidden();
  await input.fill("z docs/needle.md");
  await expect(result).toBeVisible();
  await result.click();
  const file = path.join(root, "z docs", "needle.md");
  const bar = ui("file-panel-bar");
  const select = async (name) => {
    const button = bar.getByRole("button", { name, exact: true });
    await button.click();
    await expect(button).toHaveAttribute("aria-selected", "true");
  };
  const heading = (text) => page.getByText(text, { exact: true }).filter({ visible: true }).first();
  await expect(heading("First heading")).toBeVisible();
  await expect(bar.getByLabel("2 lines")).toBeVisible();
  writeFileSync(file, "# Updated heading\n");
  await expect(heading("Updated heading")).toBeVisible({ timeout: 10000 });
  await select("Source");
  const editor = ui("file-source-editor").locator(".cm-content").first();
  await expect(editor).toContainText("# Updated heading");
  await editor.fill("# Saved from source\n");
  await shot("source");
  await select("Preview");
  await expect(heading("Saved from source")).toBeVisible();
  await expect.poll(() => readFileSync(file, "utf8")).toBe("# Saved from source\n");
  await shot("preview");
  console.log(
    "PASS search beyond ignored results, Markdown disk refresh, Preview/Source edits and exact save",
  );
  const png = path.join(root, "selection.png");
  writeFileSync(png, screenshot);
  await ui("files-refresh").click();
  await ui("file-explorer-tree-scroll").getByText("selection.png", { exact: true }).click();
  const canvas = ui("image-file-preview-canvas");
  const image = canvas.locator("img").first();
  await expect(image).toBeVisible();
  await expect.poll(() => image.evaluate((el) => el.naturalWidth)).toBeGreaterThan(300);
  await canvas.hover();
  const content = canvas.locator(":scope > div").first();
  const fitted = await content.boundingBox();
  await ui("zoomable-viewport-toolbar").hover();
  await page.getByRole("button", { name: "Zoom in", exact: true }).click();
  await expect
    .poll(async () => (await content.boundingBox()).width)
    .toBeGreaterThan(fitted.width * 1.2);
  await shot("local-png");
  console.log("PASS Files local synthetic screenshot preview and zoom");
}
