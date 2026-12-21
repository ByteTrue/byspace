import path from "node:path";
import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { openAddProviderArea, openSettingsHost, openSettingsHostSection } from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { submitDraftAgent, waitForDraftComposer } from "../support/helpers/command-center-agent-controls";

// These must be disabled before the worker spawns: discovery otherwise probes installed CLIs.
test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: { providers: Object.fromEntries(["claude", "codex", "opencode", "pi", "omp", "muse", "copilot"].map(id => [id, { enabled: false }])) },
  },
});

async function addAntigravity(page: Page, failure = ""): Promise<void> {
  const command = [process.execPath, path.resolve("../internal/agent/providers/testdata/acp-model-selector.cjs"), failure];
  // Bind only the catalog's executable at the process boundary. Every response, discovery,
  // model change and prompt still traverses the real daemon and the native ACP subprocess.
  // Install this before navigation/add so the default `agy` binary can never be launched.
  let bound = false;
  await page.routeWebSocket(daemonWsRoutePattern(), ws => {
    const server = ws.connectToServer();
    ws.onMessage(raw => {
      const envelope = JSON.parse(raw.toString());
      if (envelope.type === "session" && envelope.message?.type === "set_daemon_config_request" && envelope.message.config?.providers?.agy) {
        expect(envelope.message.config.providers.agy.command).toEqual(["agy", "acp"]);
        envelope.message.config.providers.agy.command = command;
        bound = true;
        server.send(JSON.stringify(envelope));
      } else {
        server.send(raw);
      }
    });
    server.onMessage(raw => ws.send(raw));
  });
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  await openAddProviderArea(page);
  await page.getByRole("textbox", { name: "Search providers" }).fill("Antigravity");
  await page.getByTestId("install-provider-agy").click();
  await expect.poll(() => bound).toBe(true);
  await expect(page.getByRole("button", { name: "Antigravity provider details", exact: true })).toBeVisible({ timeout: 30_000 });
}

async function openModels(page: Page): Promise<void> {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  await expect(page.getByTestId("combobox-desktop-container")).toBeVisible();
}

async function chooseModel(page: Page, id: string): Promise<void> {
  await openModels(page);
  await page.getByTestId("model-provider-agy").click();
  await page.getByTestId(`model-row-agy-${id}`).click();
}

async function expectThinking(page: Page, labels: string[]): Promise<void> {
  await page.getByRole("button", { name: /Select thinking option/ }).filter({ visible: true }).click();
  const menu = page.getByTestId("agent-thinking-menu");
  await expect(menu.getByRole("button")).toHaveText(labels);
  await page.keyboard.press("Escape");
}

test("Antigravity catalog and draft expose canonical models and model-specific thinking", async ({ page }, testInfo) => {
  test.setTimeout(180_000);
  await addAntigravity(page);
  const workspace = await seedWorkspace({ repoPrefix: "antigravity-controls-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openModels(page);
    await page.getByTestId("model-provider-agy").click();
    const picker = page.getByTestId("combobox-desktop-container");
    await expect(picker.locator('[data-testid^="model-row-agy-"]')).toHaveCount(6);
    for (const id of ["gemini-4-neon", "gemini-4-carbon", "gemini-pro-orchestrator-neon", "claude-opus-5-5", "custom", "custom-high"]) {
      await expect(page.getByTestId(`model-row-agy-${id}`)).toHaveCount(1);
    }
    await expect(picker).not.toContainText("Obsolete");
    await page.screenshot({ path: testInfo.outputPath("canonical-models.png") });
    await page.getByTestId("model-row-agy-gemini-4-neon").click();
    await expectThinking(page, ["Low", "Medium", "High", "Extra High"]);
    await chooseModel(page, "claude-opus-5-5");
    await expectThinking(page, ["Low", "Medium", "High"]);
    await chooseModel(page, "custom-high");
    await expectThinking(page, ["Medium"]);
    await submitDraftAgent(page, "Show the exact suffix model");
    await expect(page.getByText("Selected custom-high", { exact: true })).toBeVisible({ timeout: 30_000 });
    await expectThinking(page, ["Medium"]);
    await chooseModel(page, "gemini-pro-orchestrator-neon");
    await expect(page.getByRole("button", { name: /Select thinking option/ }).filter({ visible: true })).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("no-thinking.png") });
  } finally {
    await workspace.cleanup();
  }
});
