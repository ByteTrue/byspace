import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { TerminalE2EHarness } from "../support/helpers/terminal-dsl";
import { waitForTerminalContent } from "../support/helpers/terminal-perf";

test("reveals the exact wrapped Terminal folder in the current Workspace Files tree", async ({
  page,
}) => {
  const harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-local-links-" });
  const parent = "byspace-" + "wrapped-folder-".repeat(10) + "parent";
  const child = "exact-child";
  const directory = `./${parent}/${child}/`;
  const printed = path.join(harness.tempRepo.path, "terminal-links.cjs");
  try {
    await mkdir(path.join(harness.tempRepo.path, parent, child), { recursive: true });
    await mkdir(path.join(harness.tempRepo.path, child));
    await writeFile(path.join(harness.tempRepo.path, parent, child, "nested-only.txt"), "fixture");
    await writeFile(
      printed,
      `process.stdout.write(${JSON.stringify(directory + "\r\nLINK_READY\r\n")});\n`,
    );
    const terminal = await harness.createTerminal({ name: "wrapped-link" });
    try {
      await harness.openTerminal(page, { terminalId: terminal.id });
      await harness.setupPrompt(page);
      const surface = harness.terminalSurface(page);
      const workspaceUrl = page.url();
      await surface.pressSequentially("node terminal-links.cjs\n", { delay: 0 });
      await waitForTerminalContent(page, (output) => output.includes("LINK_READY"), 10_000);

      const point = await surface.locator(".xterm-screen").evaluate((screen, prefix) => {
        const xterm = window.__byspaceTerminal;
        if (!xterm) return null;
        const buffer = xterm.buffer.active;
        const rect = screen.getBoundingClientRect();
        for (let row = 0; row < xterm.rows; row++) {
          const line = buffer.viewportY + row;
          if (
            buffer.getLine(line)?.translateToString(true).startsWith(prefix) &&
            buffer.getLine(line + 1)?.isWrapped
          ) {
            return {
              x: rect.left + (5.5 * rect.width) / xterm.cols,
              y: rect.top + ((row + 0.5) * rect.height) / xterm.rows,
            };
          }
        }
        return null;
      }, "./byspace-wrapped-folder-");
      if (!point) throw new Error("Expected the synthetic Terminal folder to wrap");
      await page.mouse.move(point.x, point.y);
      await expect(surface.locator(".xterm-screen")).toHaveClass(/xterm-cursor-pointer/);
      await page.mouse.click(point.x, point.y);

      const tree = page.getByTestId("file-explorer-tree-scroll");
      await expect(tree).toBeVisible();
      await expect(tree.getByText("nested-only.txt", { exact: true })).toBeVisible();
      const matchingNames = tree.getByText(child, { exact: true });
      await expect(matchingNames).toHaveCount(2);
      await expect(
        matchingNames.first().locator("xpath=ancestor::*[@aria-selected][1]"),
      ).toHaveAttribute("aria-selected", "true");
      await expect(tree.getByText(parent, { exact: true })).toBeVisible();
      await expect(page).toHaveURL(workspaceUrl);
    } finally {
      await harness.killTerminal(terminal.id);
    }
  } finally {
    await harness.cleanup();
  }
});
