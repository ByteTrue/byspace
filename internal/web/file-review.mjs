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
  for (const file of ["second.txt", "audit.ts"]) {
    await ui("changes-tree-panel").getByText(file, { exact: true }).click();
    await expect(
      panel.locator('[data-diff-header-path="' + file + '"]').getByTestId(/^diff-file-\d+$/),
    ).toBeInViewport();
  }
  const first = panel.getByTestId("diff-file-0-body");
  const second = panel.getByTestId("diff-file-1-body");
  await expect(first).toBeInViewport();
  await expect(second).toBeInViewport();
  await panel.getByTestId("diff-file-0-toggle").click();
  await expect(first).toBeHidden();
  await expect(second).toBeInViewport();
  await panel.getByTestId("diff-file-0-toggle").click();
  await expect(first).toBeInViewport();
  await shot("changes");
  console.log("PASS Changes tree focuses both local file headers");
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
}
