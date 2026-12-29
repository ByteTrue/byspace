import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { runWorkspaceActionFromCommandCenter } from "../support/helpers/command-center-workspace-actions";
import { openCommandCenter, closeCommandCenter } from "../support/helpers/command-center";
import { pressDirectNewTabShortcut } from "../support/helpers/launcher";
import { TerminalE2EHarness, withTerminalInApp } from "../support/helpers/terminal-dsl";
import { waitForTerminalContent } from "../support/helpers/terminal-perf";

const capture = `
const fs = require("node:fs");
const side = process.argv[2];
fs.writeFileSync(side + ".bin", "");
process.stdin.setRawMode(true);
process.stdin.on("data", bytes => {
  fs.appendFileSync(side + ".bin", bytes);
  if (bytes.toString() === "l") process.stdout.write("\\x1b[?1004h");
});
console.log(side === "left" ? "alpha-mark\\nalpha-mark" : "beta-mark");
console.log("padding\\n".repeat(150) + "READY-" + side);
`;

test("Find searches each pane's scrollback without sending keys to either PTY", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-find-" });
  try {
    await writeFile(path.join(harness.tempRepo.path, "capture.cjs"), capture);
    await withTerminalInApp(page, harness, { name: "find" }, async () => {
      await harness.setupPrompt(page);
      const surfaces = harness.terminalSurface(page).filter({ visible: true });
      const left = surfaces.first();
      const right = surfaces.last();
      await left.pressSequentially("node capture.cjs left\n");
      await waitForTerminalContent(page, (text) => text.includes("READY-left"), 10_000);
      await runWorkspaceActionFromCommandCenter(page, "Split pane right");
      await pressDirectNewTabShortcut(page, "t");
      await expect(surfaces).toHaveCount(2);
      await expect(right.locator("textarea")).toBeFocused();
      await page.keyboard.type("node capture.cjs right");
      await page.keyboard.press("Enter");
      await waitForTerminalContent(page, (text) => text.includes("READY-right"), 10_000);

      const outputs = page.getByTestId("terminal-output").filter({ visible: true });
      const leftPane = outputs.first();
      const rightPane = outputs.last();
      const leftField = leftPane.getByRole("textbox", { name: "Find in terminal", exact: true });
      const rightField = rightPane.getByRole("textbox", { name: "Find in terminal", exact: true });
      const shortcut = "ControlOrMeta+f";
      const overlay = await openCommandCenter(page);
      await page.keyboard.press(shortcut);
      await expect(overlay).toBeVisible();
      await expect(leftField).toHaveCount(0);
      await expect(rightField).toHaveCount(0);
      await closeCommandCenter(page);
      await left.click();
      await page.keyboard.press(shortcut);
      await expect(leftField).toBeFocused();
      await leftField.dispatchEvent("keydown", { key: "Escape", isComposing: true });
      await expect(leftField).toBeFocused();
      await page.keyboard.type("alpha-mark");
      await expect(leftPane.getByText("2/2", { exact: true })).toBeVisible();
      await expect(left.locator(".xterm-decoration").first()).toBeVisible();
      await page.keyboard.press("Enter");
      await expect(leftPane.getByText("1/2", { exact: true })).toBeVisible();
      await page.keyboard.press("Shift+Enter");
      await expect(leftPane.getByText("2/2", { exact: true })).toBeVisible();

      await right.click();
      await page.keyboard.press(shortcut);
      await expect(rightField).toBeFocused();
      await page.keyboard.type("alpha-mark");
      await expect(rightPane.getByText("0/0", { exact: true })).toBeVisible();
      await rightField.fill("beta-mark");
      await expect(rightPane.getByText("1/1", { exact: true })).toBeVisible();
      await expect(leftField).toHaveValue("alpha-mark");
      await expect(leftPane.getByText("2/2", { exact: true })).toBeVisible();
      await leftField.click();
      await page.keyboard.press("End");
      await page.keyboard.type("x");
      await expect(leftField).toHaveValue("alpha-markx");
      await page.keyboard.press("Backspace");
      await rightField.click();
      await expect(rightField).toBeFocused();
      await page.keyboard.press("Escape");
      await expect(right.locator("textarea")).toBeFocused();
      await expect(right.locator(".xterm-decoration")).toHaveCount(0);
      await page.keyboard.press("r");
      await left.click();
      await page.keyboard.press(shortcut);
      await expect(leftField).toHaveValue("alpha-mark");
      await page.keyboard.press("Escape");
      await expect(left.locator("textarea")).toBeFocused();
      await expect(left.locator(".xterm-decoration")).toHaveCount(0);
      await page.keyboard.press(shortcut);
      await expect(leftField).toHaveValue("");
      await leftField.fill("alpha-mark");
      await left.click();
      await expect(left.locator("textarea")).toBeFocused();
      await page.keyboard.press("Escape");
      await expect(leftField).toHaveCount(0);
      await expect(left.locator("textarea")).toBeFocused();
      await page.keyboard.press(shortcut);
      await leftField.fill("alpha-mark");
      await left.click();
      await page.keyboard.press("l");

      // The deliberate l enables DECSET 1004, which immediately reports terminal focus.
      const readLeft = () => readFile(path.join(harness.tempRepo.path, "left.bin"), "utf8");
      await expect.poll(readLeft).toBe("l\x1b[I");
      await leftPane.getByRole("button", { name: "Next match", exact: true }).click();
      await leftPane.getByRole("button", { name: "Close Find", exact: true }).click();
      await expect(left.locator("textarea")).toBeFocused();
      await page.keyboard.press("z");
      await expect.poll(readLeft).toBe("l\x1b[Iz");
      await expect
        .poll(() => readFile(path.join(harness.tempRepo.path, "right.bin"), "utf8"))
        .toBe("r");
    });
  } finally {
    await harness.cleanup();
  }
});
