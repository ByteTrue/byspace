import { readFile } from "node:fs/promises";
import path from "node:path";
import { waitForTerminalContent } from "../support/helpers/terminal-perf";
import type { WebSocketRoute } from "@playwright/test";
import { expect, test, type Page } from "../support/fixtures";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { gotoWorkspace, pressDirectNewTabShortcut } from "../support/helpers/launcher";
import { TerminalE2EHarness } from "../support/helpers/terminal-dsl";
import { waitForWorkspaceTabsVisible } from "../support/helpers/workspace-tabs";

function sessionMessage(frame: string | Buffer) {
  if (typeof frame !== "string") return null;
  const envelope = JSON.parse(frame);
  return envelope.type === "session" ? envelope.message : null;
}

async function refuseFirstCreate(page: Page) {
  let creates = 0;
  await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
    const host = browser.connectToServer();
    host.onMessage((frame) => browser.send(frame));
    browser.onMessage((frame) => {
      const request = sessionMessage(frame);
      if (request?.type === "terminal.create.request" && ++creates === 1) {
        browser.send(
          JSON.stringify({
            type: "session",
            message: {
              type: "terminal.create.response",
              payload: {
                requestId: request.requestId,
                terminal: null,
                error: "Could not start PTY",
              },
            },
          }),
        );
        return;
      }
      host.send(frame);
    });
  });
  return () => creates;
}

test("retries a confirmed Terminal start failure from the workspace", async ({ page }) => {
  const harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-start-retry-" });
  try {
    const createCount = await refuseFirstCreate(page);
    await gotoWorkspace(page, harness.workspaceId);
    await waitForWorkspaceTabsVisible(page);
    await pressDirectNewTabShortcut(page, "t");

    await expect(
      page.getByRole("alert").filter({ hasText: "Terminal could not start" }),
    ).toBeVisible();
    await expect(page.getByTestId("terminal-surface")).toHaveCount(0);
    await page.getByRole("button", { name: "Retry Terminal start" }).click();
    await expect(page.getByTestId("terminal-surface")).toBeVisible();
    expect(createCount()).toBe(2);
    const list = await harness.connection.terminal.listTerminals(harness.tempRepo.path, undefined, {
      workspaceId: harness.workspaceId,
    });
    expect(list.terminals).toHaveLength(1);
  } finally {
    await harness.cleanup();
  }
});

test("blocks input on a refused attachment and retries the same terminal", async ({ page }) => {
  const harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-attach-retry-" });
  try {
    const marker = path.join(harness.tempRepo.path, "input");
    const terminal = await harness.createTerminal({
      name: "capture",
      command: process.execPath,
      args: [
        "-e",
        `const fs = require('node:fs');
        fs.writeFileSync('input', '');
        process.stdin.setRawMode(true);
        process.stdin.on('data', data => fs.appendFileSync('input', data));
        console.log('CAPTURE READY');`,
      ],
    });
    const retry = Promise.withResolvers<{
      host: WebSocketRoute;
      browser: WebSocketRoute;
      frame: string | Buffer;
    }>();
    const attempts: string[] = [];
    await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
      const host = browser.connectToServer();
      host.onMessage((frame) => browser.send(frame));
      browser.onMessage((frame) => {
        const request = sessionMessage(frame);
        if (request?.type === "terminal.subscribe.request") {
          attempts.push(request.terminalId);
          if (attempts.length === 1) {
            browser.send(
              JSON.stringify({
                type: "session",
                message: {
                  type: "terminal.subscribe.response",
                  payload: {
                    requestId: request.requestId,
                    terminalId: terminal.id,
                    error: "Synthetic attach failure",
                  },
                },
              }),
            );
            return;
          }
          if (attempts.length === 2) {
            retry.resolve({ host, browser, frame });
            return;
          }
        }
        host.send(frame);
      });
    });
    await harness.openTerminal(page, { terminalId: terminal.id });
    const surface = harness.terminalSurface(page);
    const textarea = surface.locator("textarea");
    await textarea.press("x");
    await expect(
      page.getByRole("alert").filter({ hasText: "Terminal could not attach" }),
    ).toBeVisible();
    await page.getByRole("button", { name: "Retry attachment" }).click();
    const held = await retry.promise;
    await textarea.pressSequentially("ab");
    await textarea.evaluate((element) => {
      const clipboardData = new DataTransfer();
      clipboardData.setData("text/plain", "unsafe\ncommand");
      element.dispatchEvent(
        new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }),
      );
    });
    expect(await readFile(marker, "utf8")).toBe("");
    held.host.send(held.frame);
    await waitForTerminalContent(page, (value) => value.includes("CAPTURE READY"), 10_000);
    await expect(page.locator('[data-terminal-input="live"]')).toBeVisible();
    await textarea.press("y");
    await expect.poll(() => readFile(marker, "utf8")).toBe("aby");
    expect(attempts).toEqual([terminal.id, terminal.id]);

    held.browser.send(
      JSON.stringify({
        type: "session",
        message: { type: "terminal_stream_exit", payload: { terminalId: terminal.id } },
      }),
    );
    await expect(page.getByText("Terminal has ended.", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Start a new Terminal" })).toBeVisible();
    await textarea.press("z");
    expect(await readFile(marker, "utf8")).toBe("aby");
    await waitForTerminalContent(page, (value) => value.includes("CAPTURE READY"), 10_000);
  } finally {
    await harness.cleanup();
  }
});

test("offers the Host's real Terminal after a lost launch reply without launching again", async ({
  page,
}) => {
  const harness = await TerminalE2EHarness.create({ tempPrefix: "terminal-start-unknown-" });
  try {
    let creates = 0;
    await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
      const host = browser.connectToServer();
      browser.onMessage((frame) => {
        if (sessionMessage(frame)?.type === "terminal.create.request") creates += 1;
        host.send(frame);
      });
      host.onMessage((frame) => {
        if (sessionMessage(frame)?.type === "terminal.create.response") {
          void browser.close({ code: 1011, reason: "Synthetic lost reply" });
          return;
        }
        browser.send(frame);
      });
    });
    await gotoWorkspace(page, harness.workspaceId);
    await waitForWorkspaceTabsVisible(page);
    await pressDirectNewTabShortcut(page, "t");
    const listTerminals = () =>
      harness.connection.terminal.listTerminals(harness.tempRepo.path, undefined, {
        workspaceId: harness.workspaceId,
      });
    await expect.poll(async () => (await listTerminals()).terminals.length).toBe(1);
    const [terminal] = (await listTerminals()).terminals;
    await expect(
      page.getByText("The Host did not confirm the start.", { exact: false }),
    ).toBeVisible();
    await expect(page.getByRole("button", { name: "Retry Terminal start" })).toHaveCount(0);
    await expect(page.locator(`[data-testid="workspace-tab-terminal_${terminal.id}"]`)).toHaveCount(
      0,
    );
    await page
      .getByRole("button", { name: `Open ${terminal.title || terminal.name} (${terminal.id})` })
      .click();
    await expect(
      page.locator(`[data-testid="workspace-tab-terminal_${terminal.id}"]`),
    ).toBeVisible();
    expect(creates).toBe(1);
  } finally {
    await harness.cleanup();
  }
});
