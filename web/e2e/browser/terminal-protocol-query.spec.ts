import { writeFile } from "node:fs/promises";
import path from "node:path";
import { test, expect } from "../support/fixtures";
import { TerminalE2EHarness } from "../support/helpers/terminal-dsl";
import { getTerminalBufferText, waitForTerminalContent } from "../support/helpers/terminal-perf";

const OSC11_CAPTURE_SCRIPT = `
let captured = Buffer.alloc(0);

process.stdin.setRawMode(true);
process.stdin.on("data", (chunk) => {
  captured = Buffer.concat([captured, chunk]);
});
process.stdout.write("\\x1b]11;?\\x07");
// Collect the entire reply window so a second responder fails the test.
setTimeout(() => {
  process.stdout.write("BYSPACE_OSC11_CAPTURE:" + captured.toString("hex") + ":END\\n");
  process.exit(0);
}, 700);
`;

test.describe("Terminal protocol queries", () => {
  let harness: TerminalE2EHarness;

  test.beforeAll(async () => {
    harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-protocol-query-" });
    await writeFile(path.join(harness.tempRepo.path, "osc11-capture.cjs"), OSC11_CAPTURE_SCRIPT);
  });

  test.afterAll(async () => {
    await harness?.cleanup();
  });

  test("does not send browser OSC 11 color-query replies back to the PTY", async ({ page }) => {
    const terminalInstance = await harness.createTerminal({ name: "osc11-query" });
    try {
      await harness.openTerminal(page, { terminalId: terminalInstance.id });
      await harness.setupPrompt(page);

      const terminal = harness.terminalSurface(page);
      await terminal.pressSequentially("node osc11-capture.cjs\n", { delay: 0 });

      await waitForTerminalContent(page, (text) => text.includes("BYSPACE_OSC11_CAPTURE:"), 10_000);
      const background = await page.evaluate(() => {
        const view = window as Window & {
          __byspaceTerminal?: { options: { theme?: { background?: string } } };
        };
        return view.__byspaceTerminal?.options.theme?.background;
      });
      expect(background).toMatch(/^#[a-fA-F0-9]{6}$/);
      const rgb = background!
        .slice(1)
        .toLowerCase()
        .match(/../g)!
        .map((pair) => pair.repeat(2))
        .join("/");
      const expected = Buffer.from(`\x1b]11;rgb:${rgb}\x1b\\`).toString("hex");
      const text = (await getTerminalBufferText(page)).replace(/\s/g, "");
      expect(text).toContain(`BYSPACE_OSC11_CAPTURE:${expected}:END`);
    } finally {
      await harness.killTerminal(terminalInstance.id);
    }
  });
});
