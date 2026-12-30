import { createHash } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, type Locator, type Page } from "@playwright/test";
import { test } from "../support/fixtures";
import { TerminalE2EHarness } from "../support/helpers/terminal-dsl";
import { setupDeterministicPrompt, waitForTerminalContent } from "../support/helpers/terminal-perf";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";

const CAPTURE_SCRIPT = `
const fs = require("node:fs");
let captured = Buffer.alloc(0);

function finish() {
  fs.writeFileSync(
    process.argv[3] ?? "clipboard-capture.json",
    JSON.stringify({ captured: captured.toString("base64") }),
  );
  process.stdout.write("\\x1b[?2004l\\r\\nBYSPACE_CLIPBOARD_CAPTURED\\r\\n");
  process.exit(0);
}

if (process.argv[2] !== "no-mode") {
  process.stdout.write("\\x1b[?2004h");
}
process.stdout.write("BYSPACE_CLIPBOARD_READY\\r\\n");
if (process.stdin.isTTY) {
  process.stdin.setRawMode(true);
}
process.stdin.resume();
process.stdin.on("data", (chunk) => {
  captured = Buffer.concat([captured, chunk]);
  if (captured.includes(Buffer.from("\\x1b[201~"))) {
    finish();
  }
});
setTimeout(finish, Number(process.argv[4] ?? 10_000));
`;

const IMAGE_BYTES = [137, 80, 78, 71, 13, 10, 26, 10];
const MULTILINE_CLIPBOARD_TEXT = "first line\nsecond\x1bline";
const MULTILINE_CLIPBOARD_INPUT = "\x1b[200~first line\rsecond\u241bline\x1b[201~";
const PLAIN_MULTILINE_CLIPBOARD_TEXT = "first line\nsecond line";
const PLAIN_MULTILINE_CLIPBOARD_INPUT = "\x1b[200~first line\rsecond line\x1b[201~";
const COMPACT_SELECTION_TARGET = "MOBILE COPY TARGET";
const COMPACT_SELECTION_SCRIPT = `
for (let index = 1; index <= 50; index += 1) {
  process.stdout.write(\`scroll-\${index}\\n\`);
}
process.stdout.write("\\x1b[?1000h${COMPACT_SELECTION_TARGET}\\n");
`;
const COMPACT_CLICK_INPUT_SCRIPT = `process.stdout.write("CLICK_INPUT_MARKER\\n");\n`;

async function dispatchTerminalPaste(
  terminal: Locator,
  clipboard: {
    text?: string;
    image?: { bytes: number[]; name: string; type: string };
  },
): Promise<void> {
  await terminal.locator("textarea").evaluate((textarea, { text, image }) => {
    const clipboardData = new DataTransfer();
    if (text !== undefined) {
      clipboardData.setData("text/plain", text);
    }
    if (image) {
      clipboardData.items.add(
        new File([Uint8Array.from(image.bytes)], image.name, { type: image.type }),
      );
    }
    textarea.dispatchEvent(
      new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData }),
    );
  }, clipboard);
}

async function readCapturedInput(
  repoPath: string,
  captureName = "clipboard-capture.json",
): Promise<string> {
  const capture = JSON.parse(await readFile(path.join(repoPath, captureName), "utf8")) as {
    captured: string;
  };
  return Buffer.from(capture.captured, "base64").toString("utf8");
}

async function expectCapturedInput(repoPath: string, captureName: string, input: string) {
  await expect
    .poll(async () => {
      try {
        return await readCapturedInput(repoPath, captureName);
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === "ENOENT") return "";
        throw error;
      }
    })
    .toBe(input);
}

function sha256(bytes: Uint8Array): string {
  return createHash("sha256").update(bytes).digest("hex");
}

// These fixtures start the Host on the test machine. Check its native
// quoting independently of the browser platform and production formatter.
function expectUploadFrame(input: string, count: number): string[] {
  const windows = path.sep === "\\";
  const quote = windows ? '"' : "'";
  const start = "\x1b[200~";
  const end = "\x1b[201~";
  const words = input.slice(start.length + 1, -(end.length + 1)).split(quote + " " + quote);
  expect(words).toHaveLength(count);
  const paths = words.map((word) => (windows ? word : word.replaceAll("'\\''", "'")));
  const quoted = paths.map(
    (file) => quote + (windows ? file : file.replaceAll("'", "'\\''")) + quote,
  );
  expect(input).toBe(start + quoted.join(" ") + end);
  return paths;
}

async function expectUploadedBytes(
  uploadedPath: string,
  bytes: number[],
  hostHome = process.env.E2E_BYSPACE_HOME,
) {
  expect(hostHome).toBeTruthy();
  expect(
    path.relative(path.join(hostHome!, "uploads"), uploadedPath).split(path.sep).join("/"),
  ).toMatch(/^up_[0-9a-f]{16}\/[^/]+$/);
  expect(sha256(await readFile(uploadedPath))).toBe(sha256(Uint8Array.from(bytes)));
}

async function installWindowsPlatform(page: Page): Promise<void> {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "platform", {
      configurable: true,
      value: "Win32",
    });
  });
}

async function waitForCapture(page: Page): Promise<void> {
  await waitForTerminalContent(page, (text) => text.includes("BYSPACE_CLIPBOARD_CAPTURED"), 10_000);
}

function readClipboard(page: Page): Promise<string> {
  return page.evaluate(() => navigator.clipboard.readText());
}

function readTerminalViewportY(page: Page): Promise<number> {
  return page.evaluate(() => window.__byspaceTerminal?.buffer.active.viewportY ?? 0);
}

test.describe("Terminal clipboard", () => {
  let harness: TerminalE2EHarness;

  test.beforeAll(async () => {
    harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-clipboard-" });
    await writeFile(path.join(harness.tempRepo.path, "clipboard-capture.cjs"), CAPTURE_SCRIPT);
    await writeFile(
      path.join(harness.tempRepo.path, "clipboard-selection-output.cjs"),
      COMPACT_SELECTION_SCRIPT,
    );
    await writeFile(
      path.join(harness.tempRepo.path, "clipboard-click-input.cjs"),
      COMPACT_CLICK_INPUT_SCRIPT,
    );
  });

  test.afterAll(async () => {
    await harness?.cleanup();
  });

  for (const trigger of ["paste-event", "windows-alt-v"] as const) {
    test(`uploads a clipboard image through ${trigger} and pastes one bracketed daemon path`, async ({
      page,
    }) => {
      if (trigger === "windows-alt-v") {
        await page.addInitScript(
          ({ bytes }) => {
            const imageBytes = Uint8Array.from(bytes);
            Object.defineProperty(navigator, "platform", {
              configurable: true,
              value: "Win32",
            });
            Object.defineProperty(navigator, "clipboard", {
              configurable: true,
              value: {
                read: async () => [
                  {
                    types: ["image/png"],
                    getType: async () => new Blob([imageBytes], { type: "image/png" }),
                  },
                ],
              },
            });
          },
          { bytes: IMAGE_BYTES },
        );
      }

      const terminalInstance = await harness.createTerminal({ name: `clipboard-${trigger}` });
      try {
        await harness.openTerminal(page, { terminalId: terminalInstance.id });
        await harness.setupPrompt(page);
        const terminal = harness.terminalSurface(page);
        await terminal.pressSequentially("node clipboard-capture.cjs\n", { delay: 0 });
        await waitForTerminalContent(
          page,
          (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
          10_000,
        );
        await page.waitForFunction(
          () => window.__byspaceTerminal?.modes.bracketedPasteMode === true,
        );

        if (trigger === "paste-event") {
          await dispatchTerminalPaste(terminal, {
            image: { bytes: IMAGE_BYTES, name: "clipboard.png", type: "image/png" },
          });
        } else {
          await terminal.press("Alt+v");
        }
        await waitForCapture(page);

        const input = await readCapturedInput(harness.tempRepo.path);
        expect(input.startsWith("\x1b[200~")).toBe(true);
        expect(input.endsWith("\x1b[201~")).toBe(true);
        const uploadedPath = expectUploadFrame(input, 1)[0]!;
        expect(uploadedPath).toContain(`${path.sep}uploads${path.sep}`);
        await expectUploadedBytes(uploadedPath, IMAGE_BYTES);
      } finally {
        await harness.killTerminal(terminalInstance.id);
      }
    });
  }

  test("prefers a clipboard image over text from the same paste event", async ({ page }) => {
    const clipboardText = "/Users/example/PixPin/capture.jpg";
    const terminalInstance = await harness.createTerminal({ name: "clipboard-text-image" });
    try {
      await harness.openTerminal(page, { terminalId: terminalInstance.id });
      await harness.setupPrompt(page);
      const terminal = harness.terminalSurface(page);
      await terminal.pressSequentially("node clipboard-capture.cjs\n", { delay: 0 });
      await waitForTerminalContent(
        page,
        (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
        10_000,
      );

      await dispatchTerminalPaste(terminal, {
        text: clipboardText,
        image: { bytes: IMAGE_BYTES, name: "clipboard.png", type: "image/png" },
      });
      await waitForCapture(page);

      const input = await readCapturedInput(harness.tempRepo.path);
      const uploadedPath = expectUploadFrame(input, 1)[0]!;
      expect(uploadedPath).not.toBe(clipboardText);
      expect(uploadedPath).toContain(`${path.sep}uploads${path.sep}`);
      await expectUploadedBytes(uploadedPath, IMAGE_BYTES);
    } finally {
      await harness.killTerminal(terminalInstance.id);
    }
  });

  test("drops mixed browser files as one ordered path sequence on a separate Host", async ({
    page,
  }) => {
    const files = [
      { name: "a space ' 雪.txt", type: "text/plain", bytes: [65, 10] },
      { name: "small image.png", type: "image/png", bytes: IMAGE_BYTES },
    ];
    const clientPath = "/untrusted-client-only/a space ' 雪.txt";
    const host = await startIsolatedHostDaemon("terminal-file-paste-secondary", {
      daemonConfig: { terminalDefaultShell: process.env.ComSpec },
    });
    try {
      const remote = await seedWorkspace({ repoPrefix: "terminal-file-paste-", port: host.port });
      try {
        await writeFile(path.join(remote.repoPath, "capture.cjs"), CAPTURE_SCRIPT);
        const { terminal, error } = await remote.connection.terminal.createTerminal(
          remote.repoPath,
          "mixed-drop",
          undefined,
          {
            workspaceId: remote.workspaceId,
          },
        );
        if (!terminal) throw new Error(error ?? "Could not start remote clipboard capture");
        await seedSavedSettingsHosts(page, [
          {
            serverId: host.serverId,
            label: "Secondary Terminal Host",
            endpoint: `127.0.0.1:${host.port}`,
          },
        ]);
        const route = buildHostWorkspaceRoute(host.serverId, remote.workspaceId);
        await page.goto(`${route}?open=${encodeURIComponent(`terminal:${terminal.id}`)}`);
        const tab = page.getByTestId(`workspace-tab-terminal_${terminal.id}`);
        await tab.click({ timeout: 30_000 });
        const surface = harness.terminalSurface(page);
        await surface.click({ timeout: 30_000 });
        await setupDeterministicPrompt(page);
        await surface.pressSequentially("node capture.cjs\n", { delay: 0 });
        await waitForTerminalContent(
          page,
          (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
          10_000,
        );
        await page.waitForFunction(
          () => window.__byspaceTerminal?.modes.bracketedPasteMode === true,
        );

        await surface.evaluate(
          (element, { fixtures, mockedPath }) => {
            const dataTransfer = new DataTransfer();
            for (const { name, type, bytes } of fixtures) {
              const file = new File([Uint8Array.from(bytes)], name, { type });
              Object.defineProperty(file, "path", { value: mockedPath });
              dataTransfer.items.add(file);
            }
            element.dispatchEvent(
              new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer }),
            );
          },
          { fixtures: files, mockedPath: clientPath },
        );
        await expect(page.getByText("File paths sent to Terminal", { exact: true })).toBeVisible();
        await expect(surface.locator("textarea")).toBeFocused();
        await waitForCapture(page);

        const input = await readCapturedInput(remote.repoPath);
        const uploadedPaths = expectUploadFrame(input, files.length);
        expect(input).not.toContain(clientPath);
        for (const [index, file] of files.entries()) {
          expect(path.basename(uploadedPaths[index]!)).toBe(file.name);
          await expectUploadedBytes(uploadedPaths[index]!, file.bytes, host.byspaceHome);
        }
      } finally {
        await remote.cleanup();
      }
    } finally {
      await host.close();
    }
  });

  test("drops a delayed clipboard read after switching live Terminal tabs", async ({ page }) => {
    await page.addInitScript(() => {
      const getType = async () => new Blob([Uint8Array.from([1, 2])], { type: "image/png" });
      Object.defineProperty(navigator, "platform", { configurable: true, value: "Win32" });
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: {
          read: async () => {
            const release = Promise.withResolvers<Event>();
            window.addEventListener("resolve-clipboard-fixture", release.resolve, { once: true });
            document.documentElement.dataset.clipboardReadStarted = "true";
            await release.promise;
            return [{ types: ["image/png"], getType }];
          },
        },
      });
    });
    const origin = await harness.createTerminal({
      name: "stale-clipboard-origin",
      command: process.execPath,
      args: ["clipboard-capture.cjs", "bracketed", "origin-capture.json", "180000"],
    });
    const destination = await harness.createTerminal({
      name: "stale-clipboard-destination",
      command: process.execPath,
      args: ["clipboard-capture.cjs", "bracketed", "destination-capture.json", "180000"],
    });

    try {
      await harness.openTerminal(page, { terminalId: origin.id });
      await waitForTerminalContent(
        page,
        (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
        10_000,
      );
      const terminal = harness.terminalSurface(page).filter({ visible: true });
      await terminal.press("Alt+v");
      await expect(page.locator("html")).toHaveAttribute("data-clipboard-read-started", "true");

      await page.getByTestId(`workspace-tab-terminal_${destination.id}`).click();
      await waitForTerminalContent(
        page,
        (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
        10_000,
      );
      await expect(
        page.getByTestId("terminal-attach-loading").filter({ visible: true }),
      ).toHaveCount(0);
      await terminal.locator("textarea").focus();
      await page.evaluate(() => window.dispatchEvent(new Event("resolve-clipboard-fixture")));
      await dispatchTerminalPaste(terminal, { text: "CURRENT" });
      await expectCapturedInput(
        harness.tempRepo.path,
        "destination-capture.json",
        "\x1b[200~CURRENT\x1b[201~",
      );
      await expect(page.getByText("File paths sent to Terminal")).toHaveCount(0);

      await page.getByTestId(`workspace-tab-terminal_${origin.id}`).click();
      await expect(
        page.getByTestId("terminal-attach-loading").filter({ visible: true }),
      ).toHaveCount(0);
      await terminal.locator("textarea").focus();
      await dispatchTerminalPaste(terminal, { text: "ORIGIN" });
      await expectCapturedInput(
        harness.tempRepo.path,
        "origin-capture.json",
        "\x1b[200~ORIGIN\x1b[201~",
      );
    } finally {
      await harness.killTerminal(origin.id);
      await harness.killTerminal(destination.id);
    }
  });

  test("captures one framed Windows multiline paste without reported mode state", async ({
    page,
  }) => {
    await installWindowsPlatform(page);

    const terminalInstance = await harness.createTerminal({ name: "clipboard-text-windows" });
    try {
      await harness.openTerminal(page, { terminalId: terminalInstance.id });
      await harness.setupPrompt(page);
      const terminal = harness.terminalSurface(page);
      await terminal.pressSequentially("node clipboard-capture.cjs no-mode\n", { delay: 0 });
      await waitForTerminalContent(
        page,
        (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
        10_000,
      );
      await page.waitForFunction(
        () => window.__byspaceTerminal?.modes.bracketedPasteMode === false,
      );

      await dispatchTerminalPaste(terminal, { text: MULTILINE_CLIPBOARD_TEXT });
      await waitForCapture(page);

      await expect
        .poll(() => readCapturedInput(harness.tempRepo.path))
        .toBe(MULTILINE_CLIPBOARD_INPUT);
    } finally {
      await harness.killTerminal(terminalInstance.id);
    }
  });

  test("captures framed multiline text after mode replay on page reload", async ({ page }) => {
    await installWindowsPlatform(page);

    const terminalInstance = await harness.createTerminal({ name: "clipboard-text-snapshot" });
    try {
      await harness.openTerminal(page, { terminalId: terminalInstance.id });
      await harness.setupPrompt(page);
      let terminal = harness.terminalSurface(page);
      await terminal.pressSequentially("node clipboard-capture.cjs\n", { delay: 0 });
      await waitForTerminalContent(
        page,
        (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
        10_000,
      );

      await page.reload();
      terminal = harness.terminalSurface(page);
      await terminal.waitFor({ state: "visible" });
      await waitForTerminalContent(
        page,
        (text) => text.includes("BYSPACE_CLIPBOARD_READY"),
        10_000,
      );
      await page.waitForFunction(() => window.__byspaceTerminal?.modes.bracketedPasteMode === true);

      await dispatchTerminalPaste(terminal, { text: PLAIN_MULTILINE_CLIPBOARD_TEXT });
      await waitForCapture(page);

      await expect
        .poll(() => readCapturedInput(harness.tempRepo.path))
        .toBe(PLAIN_MULTILINE_CLIPBOARD_INPUT);
    } finally {
      await harness.killTerminal(terminalInstance.id);
    }
  });

  test("copies text selected by long-press on a compact terminal", async ({ context, page }) => {
    const target = COMPACT_SELECTION_TARGET;
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    const terminalInstance = await harness.createTerminal({ name: "clipboard-mobile-copy" });

    try {
      await harness.openTerminal(page, { terminalId: terminalInstance.id });
      await page.setViewportSize({ width: 390, height: 844 });

      const terminal = harness.terminalSurface(page);
      await terminal.waitFor({ state: "visible", timeout: 30_000 });
      await page
        .getByTestId("terminal-attach-loading")
        .waitFor({ state: "hidden", timeout: 10_000 })
        .catch(() => {});
      await terminal.click();
      await harness.setupPrompt(page);
      await terminal.pressSequentially("node clipboard-selection-output.cjs\n", { delay: 0 });
      await waitForTerminalContent(page, (text) => text.includes(target), 10_000);

      const coordinates = await terminal
        .locator(".xterm-screen")
        .evaluate((screen, selectedText) => {
          const browserTerminal = (
            window as Window & {
              __byspaceTerminal?: {
                dimensions?: { css: { cell: { width: number; height: number } } };
                buffer: {
                  active: {
                    length: number;
                    viewportY: number;
                    getLine: (
                      row: number,
                    ) => { translateToString: (trimRight: boolean) => string } | undefined;
                  };
                };
              };
            }
          ).__byspaceTerminal;
          const cell = browserTerminal?.dimensions?.css.cell;
          if (!browserTerminal || !cell) {
            throw new Error("Terminal dimensions are unavailable");
          }

          const buffer = browserTerminal.buffer.active;
          let targetRow = -1;
          let targetColumn = -1;
          for (let row = buffer.viewportY; row < buffer.length; row += 1) {
            const column = buffer.getLine(row)?.translateToString(true).indexOf(selectedText) ?? -1;
            if (column >= 0) {
              targetRow = row;
              targetColumn = column;
            }
          }
          if (targetRow < buffer.viewportY || targetColumn < 0) {
            throw new Error("Expected copy target to be visible in terminal buffer");
          }

          const bounds = screen.getBoundingClientRect();
          return {
            startX: bounds.left + (targetColumn + 0.5) * cell.width,
            endX: bounds.left + (targetColumn + selectedText.length - 0.5) * cell.width,
            y: bounds.top + (targetRow - buffer.viewportY + 0.5) * cell.height,
            scrollX: bounds.left + cell.width,
            scrollY: bounds.top + cell.height / 2,
            scrollDistance: cell.height * 5,
          };
        }, target);

      const terminalUrl = page.url();
      const cdp = await context.newCDPSession(page);
      try {
        await cdp.send("Emulation.setTouchEmulationEnabled", {
          enabled: true,
          maxTouchPoints: 1,
        });
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchStart",
          touchPoints: [{ x: coordinates.startX, y: coordinates.y }],
        });
        await page.waitForTimeout(600);
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchMove",
          touchPoints: [{ x: coordinates.endX, y: coordinates.y }],
        });
        await page.waitForTimeout(50);
        await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });

        const copyButton = page.getByTestId("terminal-copy");
        await expect(copyButton).toBeVisible();
        await expect(terminal).toBeVisible();
        expect(page.url()).toBe(terminalUrl);
        await copyButton.click();
        await expect.poll(() => readClipboard(page)).toBe(target);

        await terminal.click();
        await terminal.pressSequentially("node clipboard-click-input.cjs\n", { delay: 0 });
        await waitForTerminalContent(page, (text) => text.includes("CLICK_INPUT_MARKER"), 10_000);

        const viewportBefore = await readTerminalViewportY(page);
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchStart",
          touchPoints: [{ x: coordinates.scrollX, y: coordinates.scrollY }],
        });
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchMove",
          touchPoints: [
            {
              x: coordinates.scrollX,
              y: coordinates.scrollY + coordinates.scrollDistance,
            },
          ],
        });
        await page.waitForTimeout(50);
        await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
        await expect.poll(() => readTerminalViewportY(page)).not.toBe(viewportBefore);
      } finally {
        await cdp.send("Emulation.setTouchEmulationEnabled", { enabled: false });
        await cdp.detach();
      }
    } finally {
      await harness.killTerminal(terminalInstance.id);
    }
  });
});
