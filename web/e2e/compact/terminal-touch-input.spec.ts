import { readFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { TerminalE2EHarness } from "../support/helpers/terminal-dsl";
import {
  buildTerminalWorkspaceUrl,
  waitForTerminalContent,
} from "../support/helpers/terminal-perf";

test.use({ viewport: { width: 390, height: 844 } });

test("a compact Terminal swipe scrolls history or controls the mouse-aware program", async ({
  page,
  context,
}) => {
  const harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-touch-input-" });
  try {
    const terminal = await harness.createTerminal({
      name: "touch",
      command: process.execPath,
      args: [
        "-e",
        `const fs = require('node:fs');
        fs.writeFileSync('touch.bin', '');
        process.stdin.setRawMode(true);
        process.stdin.on('data', data => {
          if (data.toString() === 'm') {
            process.stdout.write('\\x1b[?1049h\\x1b[?1000h\\x1b[?1006hMOUSE READY');
          } else {
            fs.appendFileSync('touch.bin', data);
          }
        });
        console.log('history\\n'.repeat(120) + 'HISTORY READY');`,
      ],
    });
    await page.goto(buildTerminalWorkspaceUrl(harness.workspaceId, terminal.id));
    await expect(harness.terminalSurface(page)).toBeVisible();
    await waitForTerminalContent(page, (value) => value.includes("HISTORY READY"), 10_000);
    const surface = harness.terminalSurface(page);
    const box = (await surface.boundingBox())!;
    const cdp = await context.newCDPSession(page);
    const swipe = async (x: number, y: number, deltaY: number) => {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: [{ x, y: y + deltaY }],
      });
      await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    };
    const position = () => page.evaluate(() => window.__byspaceTerminal?.buffer.active.viewportY);
    const atBottom = (await position())!;
    expect(atBottom).toBeGreaterThan(0);
    await swipe(box.x + 50, box.y + 80, 96);
    await expect.poll(position).toBeLessThan(atBottom);
    const input = () => readFile(path.join(harness.tempRepo.path, "touch.bin"), "utf8");
    expect(await input()).toBe("");
    await surface.tap();
    await surface.locator("textarea").press("m");
    await waitForTerminalContent(page, (value) => value.includes("MOUSE READY"), 10_000);
    await page.waitForFunction(() => window.__byspaceTerminal?.modes.mouseTrackingMode === "vt200");
    const pagePosition = await page.evaluate(() => [scrollX, scrollY]);
    const cell = await surface.locator(".xterm-screen").evaluate((element) => {
      const rect = element.getBoundingClientRect();
      const emulator = window.__byspaceTerminal!;
      return {
        left: rect.left,
        top: rect.top,
        width: rect.width / emulator.cols,
        height: rect.height / emulator.rows,
      };
    });
    await swipe(cell.left + 6.5 * cell.width, cell.top + 8.5 * cell.height, -1.1 * cell.height);
    await expect.poll(input).toBe("\x1b[<65;7;8M");
    expect(await page.evaluate(() => [scrollX, scrollY])).toEqual(pagePosition);
  } finally {
    await harness.cleanup();
  }
});
