import { existsSync } from "node:fs";
import path from "node:path";
import { expect, test, type Page } from "../support/fixtures";
import { composerLocator, expectComposerEditable } from "../support/helpers/composer";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { buildSettingsSectionRoute } from "@/utils/host-routes";

test.beforeEach(async ({ context }) => {
  const isLoopback = (url: string) =>
    ["localhost", "127.0.0.1", "[::1]"].includes(new URL(url).hostname);
  await context.route("**/*", (route) =>
    isLoopback(route.request().url()) ? route.continue() : route.abort(),
  );
  await context.routeWebSocket("**/*", (socket) => {
    if (isLoopback(socket.url())) socket.connectToServer();
    else socket.close();
  });
});

const modifier = process.platform === "darwin" ? "Meta" : "Control";
const shortcutLabel = process.platform === "darwin" ? "⌘+Enter" : "Ctrl+Enter";

async function choose(page: Page, label: RegExp, option: string) {
  await page.getByRole("combobox", { name: label }).click();
  await page.getByRole("option", { name: option, exact: true }).click();
}

for (const viewport of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
]) {
  test.describe(`keyboard at ${viewport.width} × ${viewport.height}`, () => {
    test.use({ viewport });

    test("persists the shortcut and sends a running-turn follow-up only once", async ({
      page,
    }, testInfo) => {
      const agent = await seedMockAgentWorkspace({
        repoPrefix: "sending-shortcuts-",
        title: "Synthetic keyboard comparison",
        model: "one-minute-stream",
      });
      try {
        await page.goto(buildSettingsSectionRoute("chat"));
        const shortcut = page.getByRole("combobox", { name: /^Send shortcut:/ });
        await expect(shortcut).toHaveText("Enter");
        await shortcut.click();
        await expect(page.getByRole("option")).toHaveText(["Enter", shortcutLabel]);
        await page.screenshot({
          animations: "disabled",
          path: testInfo.outputPath("sending-options.png"),
        });
        await page.getByRole("option", { name: shortcutLabel, exact: true }).click();
        await choose(page, /^Default send:/, "Queue");
        await page.reload();
        await expect(shortcut).toHaveText(shortcutLabel);
        await expect(page.getByRole("combobox", { name: /^Default send:/ })).toHaveText("Queue");
        await expect(page.getByText(/Enter queues\. Enter inserts a new line\./)).toBeVisible();
        await page.screenshot({
          animations: "disabled",
          path: testInfo.outputPath("sending-settings.png"),
        });

        await openAgentRoute(page, agent);
        await expectComposerEditable(page);
        const composer = composerLocator(page);
        await composer.blur();
        await page.keyboard.press("Shift+Slash");
        const help = page.getByTestId("keyboard-shortcuts-dialog");
        const sendHelp = help.getByTestId("shortcut-help-row-message-input-send");
        await expect(
          sendHelp.getByText(shortcutLabel.replace("Enter", "⏎"), { exact: true }),
        ).toBeVisible();
        await page.keyboard.press("Escape");
        await expect(help).toBeHidden();

        await composer.fill("@READ");
        const suggestions = page.getByTestId("composer-autocomplete-popover");
        await expect(suggestions.getByText("README.md", { exact: true })).toBeVisible();
        await composer.press(`${modifier}+Enter`);
        await expect(composer).toHaveValue('"README.md"');
        await expect(suggestions).toBeHidden();

        await composer.fill("Synthetic idle message");
        await composer.press("Enter");
        await composer.press("Shift+Enter");
        await expect(composer).toHaveValue("Synthetic idle message\n\n");

        await composer.dispatchEvent("keydown", {
          key: "Enter",
          code: "Enter",
          ctrlKey: true,
          isComposing: true,
        });
        await expect(composer).toHaveValue("Synthetic idle message\n\n");
        await composer.blur();
        await page.keyboard.press(`${modifier}+Enter`);
        await expect(composer).toHaveValue("Synthetic idle message\n\n");
        await composer.press(`${modifier}+Enter`);
        await expect(composer).toHaveValue("");
        await expect(page.getByText("Synthetic idle message", { exact: true })).toHaveCount(1);
        await expect(page.getByRole("button", { name: /stop agent/i })).toBeVisible();

        await composer.fill("Synthetic running follow-up");
        await composer.press("Enter");
        await expect(composer).toHaveValue("Synthetic running follow-up\n");
        await composer.press(`${modifier}+Enter`);
        await expect(composer).toHaveValue("");
        await expect(page.getByRole("button", { name: "Send queued message now" })).toHaveCount(1);
        await expect(page.getByText("Synthetic running follow-up", { exact: true })).toHaveCount(1);
        await page.screenshot({
          animations: "disabled",
          path: testInfo.outputPath("queued-follow-up.png"),
        });

        await page.goto(buildSettingsSectionRoute("chat"));
        await choose(page, /^Send shortcut:/, "Enter");
        await choose(page, /^Default send:/, "Steer");
        await openAgentRoute(page, agent);
        await expectComposerEditable(page);
        await composer.fill("Synthetic alternate follow-up");
        await composer.press(`${modifier}+Enter`);
        await expect(composer).toHaveValue("");
        await expect(page.getByRole("button", { name: "Send queued message now" })).toHaveCount(2);
      } finally {
        await agent.cleanup();
      }
    });

    test("opens one terminal and leaves the key to the terminal and command center", async ({
      page,
    }, testInfo) => {
      test.skip(process.platform === "darwin", "This fixture checks non-Mac terminal input.");
      const agent = await seedMockAgentWorkspace({
        repoPrefix: "terminal-shortcuts-",
        title: "Synthetic keyboard comparison",
      });
      try {
        await openAgentRoute(page, agent);
        await expectComposerEditable(page);
        const composer = composerLocator(page);
        const tabs = page.locator('[data-testid^="workspace-tab-terminal_"]');
        await composer.focus();
        await page.keyboard.press("Control+k");
        const commandCenter = page.getByTestId("command-center-input");
        await expect(commandCenter).toBeVisible();
        await commandCenter.fill("New terminal");
        const command = page
          .getByTestId("command-center-panel")
          .getByText("New terminal", { exact: true });
        await expect(command).toBeVisible();
        await page.screenshot({
          animations: "disabled",
          path: testInfo.outputPath("terminal-command.png"),
        });
        await page.keyboard.press("Control+j");
        await expect(tabs).toHaveCount(0);
        if (viewport.width < 500) {
          await expect(page.getByTestId("workspace-tab-switcher-trigger")).toHaveText("1");
        }
        await page.keyboard.press("Escape");
        await expect(commandCenter).toBeHidden();

        await composer.focus();
        await page.keyboard.press("Control+j");
        const surface = page.getByTestId("terminal-surface").filter({ visible: true });
        await expect(surface).toBeVisible();
        if (viewport.width > 500) await expect(tabs).toHaveCount(1);
        await surface.click();
        await expect(surface.locator(".xterm-helper-textarea")).toBeFocused();
        const marker = path.join(agent.cwd, ".terminal-ctrl-j-sentinel");
        await page.keyboard.type("touch .terminal-ctrl-j-sentinel");
        await page.keyboard.press("Control+j");
        await expect.poll(() => existsSync(marker)).toBe(true);
        if (viewport.width > 500) await expect(tabs).toHaveCount(1);
        else await expect(page.getByTestId("workspace-tab-switcher-trigger")).toHaveText("2");
        await expect(surface).toHaveCount(1);
        await page.screenshot({
          animations: "disabled",
          path: testInfo.outputPath("terminal-focus.png"),
        });
      } finally {
        await agent.cleanup();
      }
    });
  });
}

test.describe("touch at 390 × 844", () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

  test("keeps touch Enter multiline and reveals the preference when a hardware chord arrives", async ({
    page,
  }, testInfo) => {
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "touch-sending-shortcuts-",
      title: "Synthetic keyboard comparison",
    });
    try {
      await page.goto(buildSettingsSectionRoute("chat"));
      const shortcut = page.getByRole("combobox", { name: /^Send shortcut:/ });
      await expect(page.getByRole("combobox", { name: /^Default send:/ })).toBeVisible();
      await expect(shortcut).toHaveCount(0);
      await page.screenshot({
        animations: "disabled",
        path: testInfo.outputPath("touch-settings.png"),
      });

      await openAgentRoute(page, agent);
      await expectComposerEditable(page);
      const composer = composerLocator(page);
      await composer.tap();
      await composer.fill("Synthetic touch draft");
      await composer.press("Enter");
      await expect(composer).toHaveValue("Synthetic touch draft\n");
      await page.keyboard.press("Shift");
      await composer.press("Enter");
      await expect(composer).toHaveValue("");
      await expect(page.getByText("Synthetic touch draft", { exact: true })).toHaveCount(1);
      await page.goto(buildSettingsSectionRoute("chat"));
      await page.keyboard.press("Shift");
      await expect(shortcut).toHaveText("Enter");
    } finally {
      await agent.cleanup();
    }
  });
});
