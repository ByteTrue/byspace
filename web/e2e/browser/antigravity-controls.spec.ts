import { accessSync, constants, mkdirSync, statSync, writeFileSync } from "node:fs";
import path from "node:path";
import {
  agentProfileRow,
  applyProfileFromPicker,
  createAgentProfileFromEmptyState,
  expectAgentProfile,
  openAgentProfileSettings,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import {
  openAddProviderArea,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { choosePermissionAction, waitForPermissionPrompt } from "../support/helpers/permissions";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  expectWorkspaceAgentConfiguration,
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

// Catalog discovery, profile editing, and workspace cleanup all cross the real daemon.
// Keep the full flow budget separate from the short per-action failure deadlines.
test.describe.configure({ timeout: 180_000 });

function fixtureCommand(scenario: string): string[] {
  const command = [
    process.execPath,
    path.resolve(import.meta.dirname, "../fixtures/antigravity-controls.mjs"),
    scenario,
    "acp",
  ];
  expect(command.length).toBeGreaterThanOrEqual(2);
  for (const argument of command) {
    expect(argument.trim().length).toBeGreaterThan(0);
    expect(argument).not.toContain("\0");
  }
  for (const file of command.slice(0, 2)) {
    expect(path.isAbsolute(file)).toBe(true);
    expect(statSync(file).isFile()).toBe(true);
    accessSync(file, constants.R_OK | constants.X_OK);
  }
  return command;
}

// Validate before even constructing worker config, not just before Add Provider saves it.
const controlledCommand = fixtureCommand("ok");
const fixtureHome = path.resolve(import.meta.dirname, "../../../.dev/antigravity-controls-home");
mkdirSync(fixtureHome, { recursive: true });

// These must be disabled before the worker spawns: discovery otherwise probes installed CLIs.
test.use({
  actionTimeout: 15_000,
  e2eDaemonEnvironment: { HOME: fixtureHome, USERPROFILE: fixtureHome },
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: Object.fromEntries(
        ["claude", "codex", "opencode", "pi", "mock"].map((id) => [
          id,
          { enabled: false, command: controlledCommand },
        ]),
      ),
    },
  },
});

test.afterEach(async () => {
  const connection = await connectToDaemon<DaemonConnection>({ connectionIdPrefix: "agy-cleanup" });
  try {
    await connection.patchDaemonConfig({ removeProviders: ["agy"], agentProfiles: [] });
  } finally {
    await connection.close();
  }
});

async function addAntigravity(page: Page, failure = ""): Promise<void> {
  const command = fixtureCommand(failure || "ok");
  // Bind only the catalog's executable at the process boundary. Every response, discovery,
  // model change and prompt still traverses the real daemon and the native ACP subprocess.
  // Install this before navigation/add so the default `agy` binary can never be launched.
  let bound = false;
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      if (
        envelope.type === "session" &&
        envelope.message?.type === "set_daemon_config_request" &&
        envelope.message.config?.providers?.agy
      ) {
        expect(envelope.message.config.providers.agy.command).toEqual(["agy", "acp"]);
        envelope.message.config.providers.agy.command = command;
        bound = true;
        server.send(JSON.stringify(envelope));
      } else {
        server.send(raw);
      }
    });
    server.onMessage((raw) => ws.send(raw));
  });
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  await openAddProviderArea(page);
  await page.getByRole("textbox", { name: "Search providers" }).fill("Antigravity");
  await page.getByRole("button", { name: "Add Antigravity", exact: true }).click();
  await expect.poll(() => bound).toBe(true);
  await expect(page.getByRole("button", { name: "Remove Antigravity", exact: true })).toBeVisible({
    timeout: 30_000,
  });
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "agy-fixture-check",
  });
  try {
    const { config } = await connection.getDaemonConfig();
    expect(config.providers?.agy?.command).toEqual(command);
    for (const id of ["claude", "codex", "opencode", "pi", "mock"]) {
      expect(config.providers?.[id]?.enabled).toBe(false);
      expect(config.providers?.[id]?.command).toEqual(controlledCommand);
    }
    writeFileSync(test.info().outputPath("fixture-command.json"), JSON.stringify(command, null, 2));
  } finally {
    await connection.close();
  }
  try {
    await expect(page.getByRole("checkbox")).toHaveCount(6);
  } catch (error) {
    await test.info().attach("catalog-before-cleanup", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    throw error;
  }
  await page.screenshot({ path: test.info().outputPath("add-provider-catalog.png") });
}

for (const [scenario, opening] of [
  ["default-middle", "claude-opus-5-5"],
  ["default-last", "custom-high"],
  ["default-no-effort", "gemini-pro-orchestrator-neon"],
]) {
  test(`Antigravity Add Provider picker keeps independent thinking with ${scenario}`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(180_000);
    await addAntigravity(page, scenario);
    const connection = await connectToDaemon<DaemonConnection>({
      connectionIdPrefix: "selector-order",
    });
    try {
      const catalog = await connection.listProviderModels("agy");
      if (!catalog.models) throw new Error(`Fixture catalog failed: ${catalog.error}`);
      expect(catalog.models.filter((model) => model.isDefault).map((model) => model.id)).toEqual([
        opening,
      ]);
      const catalogPath = testInfo.outputPath("nonfirst-catalog.json");
      writeFileSync(catalogPath, JSON.stringify(catalog, null, 2));
      await testInfo.attach("nonfirst-catalog", {
        path: catalogPath,
        contentType: "application/json",
      });
    } finally {
      await connection.close();
    }
    const workspace = await seedWorkspace({ repoPrefix: "antigravity-order-" });
    try {
      await gotoWorkspace(page, workspace.workspaceId);
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await openAntigravityModels(page);
      const picker = page.getByTestId("combobox-desktop-container");
      await expect(picker.locator('[data-testid^="model-row-agy-"]')).toHaveCount(6);
      await expect(picker).not.toContainText("Obsolete");
      await page.screenshot({ path: testInfo.outputPath("nonfirst-canonical-picker.png") });
      await page.keyboard.press("Escape");
      await chooseModel(page, "gemini-pro-orchestrator-neon");
      await expect(
        page.getByTestId("agent-thinking-selector").filter({ visible: true }),
      ).toHaveCount(0);
      await page.screenshot({ path: testInfo.outputPath("nonfirst-no-effort.png") });
      await chooseModel(page, "claude-opus-5-5");
      await expectThinking(page, ["Low", "Medium", "High"]);
      await chooseModel(page, "custom");
      await expectThinking(page, ["Low", "High"]);
      await chooseModel(page, "custom-high");
      await expectThinking(page, ["Medium"]);
      await page.screenshot({ path: testInfo.outputPath("nonfirst-genuine-suffix.png") });
    } finally {
      await workspace.cleanup();
    }
  });
}

async function openAntigravityModels(page: Page): Promise<void> {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  const picker = page.getByTestId("combobox-desktop-container");
  await expect(picker).toBeVisible();
  await expect(picker.getByTestId("model-picker-rail")).toHaveCount(0);
  await expect(picker.getByText("Antigravity", { exact: true })).toBeVisible();
}

async function chooseModel(page: Page, id: string): Promise<void> {
  await openAntigravityModels(page);
  await page.getByTestId(`model-row-agy-${id}`).click();
}

async function expectThinking(page: Page, labels: string[]): Promise<void> {
  await page
    .getByRole("button", { name: /Select thinking option/ })
    .filter({ visible: true })
    .click();
  const menu = page.getByTestId("combobox-desktop-container");
  await expect(menu.getByRole("option")).toHaveText(labels);
  await page.keyboard.press("Escape");
}

async function selectThinking(page: Page, label: string): Promise<void> {
  await page.getByTestId("agent-thinking-selector").filter({ visible: true }).click();
  await page
    .getByTestId("combobox-desktop-container")
    .getByRole("option", { name: label, exact: true })
    .click();
  await expect(
    page
      .getByRole("button", { name: `Select thinking option (${label})`, exact: true })
      .filter({ visible: true }),
  ).toBeVisible();
}

async function chooseLiveModel(page: Page, id: string): Promise<void> {
  await openAntigravityModels(page);
  await page.getByTestId(`model-row-agy-${id}`).click();
}

async function sendLivePrompt(page: Page, prompt: string, selection: string): Promise<void> {
  const composer = page
    .getByRole("textbox", { name: "Message agent...", exact: true })
    .filter({ visible: true });
  const replies = page.getByText(selection, { exact: true });
  const previousCount = await replies.count();
  await composer.fill(prompt);
  await composer.press("Enter");
  await expect(replies).toHaveCount(previousCount + 1, { timeout: 30_000 });
  await expect(replies.last()).toBeVisible();
}

async function selectMode(page: Page, label: string): Promise<void> {
  await page
    .getByRole("button", { name: /^Select agent mode \(/ })
    .filter({ visible: true })
    .click();
  await page.getByTestId("combobox-desktop-container").getByText(label, { exact: true }).click();
  await expect(
    page
      .getByRole("button", { name: `Select agent mode (${label})`, exact: true })
      .filter({ visible: true }),
  ).toBeVisible();
}

test("Antigravity starts in native default mode and reverses explicit full access", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  await addAntigravity(page);
  const workspace = await seedWorkspace({ repoPrefix: "antigravity-mode-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await chooseModel(page, "gemini-4-neon");
    const defaultControl = page
      .getByRole("button", { name: "Select agent mode (Default)", exact: true })
      .filter({ visible: true });
    await expect(defaultControl).toBeVisible();
    await submitDraftAgent(page, "Request fixture approval");
    await waitForPermissionPrompt(page);
    await page.screenshot({ path: testInfo.outputPath("native-default-approval.png") });
    await choosePermissionAction(page, "Allow");
    await expect(
      page.getByText("Permission allowed; native mode default", { exact: true }),
    ).toBeVisible();
    await expect(defaultControl).toBeVisible();

    await selectMode(page, "Full access");
    await sendLivePrompt(
      page,
      "Request fixture approval",
      "Permission allowed; native mode default",
    );
    await expect(page.getByTestId("permission-request-question")).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("explicit-full-access.png") });

    await selectMode(page, "Default");
    const composer = page
      .getByRole("textbox", { name: "Message agent...", exact: true })
      .filter({ visible: true });
    await composer.fill("Request fixture approval");
    await composer.press("Enter");
    await waitForPermissionPrompt(page);
    await page.screenshot({ path: testInfo.outputPath("restored-default-approval.png") });
    await choosePermissionAction(page, "Allow");
    await expect(
      page.getByText("Permission allowed; native mode default", { exact: true }),
    ).toHaveCount(3);
    await expect(defaultControl).toBeVisible();
  } catch (error) {
    await testInfo.attach("mode-before-cleanup", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    await page.screenshot({ path: testInfo.outputPath("mode-before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
  }
});

test("Antigravity catalog and draft expose canonical models and model-specific thinking", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  await addAntigravity(page);
  const workspace = await seedWorkspace({ repoPrefix: "antigravity-controls-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openAntigravityModels(page);
    const picker = page.getByTestId("combobox-desktop-container");
    await expect(picker.locator('[data-testid^="model-row-agy-"]')).toHaveCount(6);
    for (const id of [
      "gemini-4-neon",
      "gemini-4-carbon",
      "gemini-pro-orchestrator-neon",
      "claude-opus-5-5",
      "custom",
      "custom-high",
    ]) {
      await expect(page.getByTestId(`model-row-agy-${id}`)).toHaveCount(1);
    }
    await expect(picker).not.toContainText("Obsolete");
    await page.screenshot({ path: testInfo.outputPath("canonical-models.png") });
    await page.getByTestId("model-row-agy-gemini-4-neon").click();
    await expectThinking(page, ["Low", "Medium", "High", "Extra high"]);
    await chooseModel(page, "claude-opus-5-5");
    await expectThinking(page, ["Low", "Medium", "High"]);
    await chooseModel(page, "gemini-pro-orchestrator-neon");
    await expect(page.getByTestId("agent-thinking-selector").filter({ visible: true })).toHaveCount(
      0,
    );
    await chooseModel(page, "custom-high");
    await expectThinking(page, ["Medium"]);
    await submitDraftAgent(page, "Show the exact suffix model");
    await expect(
      page.getByText("Selected custom-high; thinking medium", { exact: true }),
    ).toBeVisible({ timeout: 30_000 });
    await expect(
      page.getByRole("button", { name: /Select thinking option/ }).filter({ visible: true }),
    ).toHaveCount(0);
    await chooseLiveModel(page, "gemini-pro-orchestrator-neon");
    await expect(
      page.getByRole("button", { name: /Select thinking option/ }).filter({ visible: true }),
    ).toHaveCount(0);
    await sendLivePrompt(
      page,
      "Show no thinking",
      "Selected gemini-pro-orchestrator-neon; thinking none",
    );
    await page.screenshot({ path: testInfo.outputPath("no-thinking.png") });
    await chooseLiveModel(page, "gemini-4-neon");
    await expectThinking(page, ["Low", "Medium", "High", "Extra high"]);
    await selectThinking(page, "Low");
    await sendLivePrompt(page, "Show live low", "Selected gemini-4-neon; thinking low");
  } catch (error) {
    await testInfo.attach("failure-ui", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
  }
});

test("Antigravity profile choices survive editing and reach draft and live controls", async ({
  page,
}, testInfo) => {
  await addAntigravity(page);
  await openAgentProfileSettings(page);
  await createAgentProfileFromEmptyState(page, {
    name: "Neon low",
    provider: "Antigravity",
    model: "Gemini 4 Neon",
    thinking: "Low",
  });
  await expectAgentProfile(page, { name: "Neon low", tags: ["Gemini 4 Neon", "Low"] });
  await agentProfileRow(page, "Neon low").click();
  const editor = page.locator(
    '[data-testid="agent-profile-drawer"], [data-testid="agent-profile-edit-modal"]',
  );
  await expect(editor.getByTestId("agent-profile-thinking-field").getByRole("tab")).toHaveText([
    "Low",
    "Medium",
    "High",
    "Extra high",
  ]);
  await expect(editor.getByRole("tab", { name: "Low", exact: true })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(editor.getByTestId("agent-profile-tier-control").getByRole("tab")).toHaveText([
    "Fast",
    "Standard",
    "Strong",
  ]);
  await expect(editor.getByTestId("agent-profile-tier-field-hint")).toHaveText(
    "Used by Chief routing to ensure Verifiers are at least as capable as Authors",
  );
  await page.screenshot({ path: testInfo.outputPath("profile-low.png") });
  await editor.getByRole("button", { name: "Cancel", exact: true }).click();
  const workspace = await seedWorkspace({ repoPrefix: "antigravity-profile-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openAntigravityModels(page);
    await applyProfileFromPicker(page, "Neon low");
    await expect(
      page.getByTestId("combined-model-selector").filter({ visible: true }),
    ).toContainText("Gemini 4 Neon");
    await expect(
      page.getByRole("button", { name: "Select thinking option (Low)", exact: true }),
    ).toBeVisible();
    await submitDraftAgent(page, "Use saved profile");
    // A profile can be applied before this workspace's native catalog is ready.
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "agy",
      model: "gemini-4-neon",
      modeId: "default",
    });
    await expect(
      page.getByText("Selected gemini-4-neon; thinking low", { exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Select thinking option (Low)", exact: true }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("profile-live.png") });
  } finally {
    await workspace.cleanup();
  }
});

test("Antigravity legacy compound profiles and exact suffix IDs remain distinct", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await addAntigravity(page);
  const profiles = await seedAgentProfiles([
    { id: "legacy-neon", name: "Legacy Neon", provider: "agy", model: "gemini-4-neon-low" },
    { id: "exact-suffix", name: "Exact suffix", provider: "agy", model: "custom-high" },
  ]);
  const workspace = await seedWorkspace({ repoPrefix: "antigravity-legacy-" });
  try {
    await openAgentProfileSettings(page);
    await expectAgentProfile(page, { name: "Legacy Neon", tags: ["Gemini 4 Neon", "Low"] });
    await agentProfileRow(page, "Legacy Neon").click();
    const editor = page.locator(
      '[data-testid="agent-profile-drawer"], [data-testid="agent-profile-edit-modal"]',
    );
    await expect(editor.getByTestId("agent-profile-model-trigger")).toContainText("Gemini 4 Neon");
    await expect(editor.getByRole("tab", { name: "Low", exact: true })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await page.screenshot({ path: testInfo.outputPath("legacy-profile.png") });
    await editor.getByRole("button", { name: "Cancel", exact: true }).click();
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openAntigravityModels(page);
    await applyProfileFromPicker(page, "Legacy Neon");
    await expect(
      page.getByTestId("combined-model-selector").filter({ visible: true }),
    ).toContainText("Gemini 4 Neon");
    await expect(
      page.getByRole("button", { name: "Select thinking option (Low)", exact: true }),
    ).toBeVisible();
    await submitDraftAgent(page, "Use legacy profile");
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "agy",
      model: "gemini-4-neon",
      modeId: "default",
    });
    await expect(page.getByText(/^Selected /)).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("legacy-before-assert.png") });
    await expect(
      page.getByText("Selected gemini-4-neon; thinking low", { exact: true }),
    ).toBeVisible();
    await expect(
      page.getByTestId("combined-model-selector").filter({ visible: true }),
    ).toContainText("Gemini 4 Neon");
    await expect(
      page.getByRole("button", { name: "Select thinking option (Low)", exact: true }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("legacy-live.png") });
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openAntigravityModels(page);
    await applyProfileFromPicker(page, "Exact suffix");
    await expect(
      page.getByTestId("combined-model-selector").filter({ visible: true }),
    ).toContainText("Genuine suffix model");
    await expectThinking(page, ["Medium"]);
    await submitDraftAgent(page, "Use exact profile");
    await expect(
      page.getByText("Selected custom-high; thinking medium", { exact: true }),
    ).toBeVisible();
  } finally {
    await workspace.cleanup();
    await profiles.restore();
  }
});

for (const scenario of ["reject", "unacknowledged"]) {
  test(`Antigravity keeps confirmed live values after a ${scenario} model switch`, async ({
    page,
  }, testInfo) => {
    await addAntigravity(page, scenario);
    const workspace = await seedWorkspace({ repoPrefix: "antigravity-failure-" });
    try {
      await gotoWorkspace(page, workspace.workspaceId);
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await chooseModel(page, "gemini-4-neon");
      await selectThinking(page, "Low");
      await submitDraftAgent(page, "Start confirmed Neon");
      await expectWorkspaceAgentConfiguration(workspace, {
        provider: "agy",
        model: "gemini-4-neon",
        modeId: "default",
      });
      await expect(
        page.getByText("Selected gemini-4-neon; thinking low", { exact: true }),
      ).toBeVisible();
      const modelControl = page.getByTestId("combined-model-selector").filter({ visible: true });
      await modelControl.evaluate((element) => {
        const labels = [element.textContent];
        const observer = new MutationObserver(() => {
          labels.push(element.textContent);
          element.setAttribute("data-observed-model-labels", JSON.stringify(labels));
        });
        element.setAttribute("data-observed-model-labels", JSON.stringify(labels));
        observer.observe(element, { childList: true, subtree: true, characterData: true });
      });
      await chooseLiveModel(page, "gemini-4-carbon");
      await expect(
        page.getByText(
          /did not confirm|not acknowledged|failed to.*model|confirm.*model|model unavailable/i,
        ),
      ).toBeVisible();
      expect(await modelControl.getAttribute("data-observed-model-labels")).not.toContain(
        "Gemini 4 Carbon",
      );
      await expect(
        page.getByTestId("combined-model-selector").filter({ visible: true }),
      ).toContainText("Gemini 4 Neon");
      await expect(
        page.getByRole("button", { name: "Select thinking option (Low)", exact: true }),
      ).toBeVisible();
      await openAntigravityModels(page);
      await expect(page.getByTestId("model-row-agy-gemini-4-neon")).toHaveAttribute(
        "aria-selected",
        "true",
      );
      await expect(page.getByTestId("model-row-agy-gemini-4-carbon")).toHaveAttribute(
        "aria-selected",
        "false",
      );
      await page.keyboard.press("Escape");
      await page.screenshot({ path: testInfo.outputPath("failed-switch.png") });
      await sendLivePrompt(
        page,
        "Verify unchanged native model",
        "Selected gemini-4-neon; thinking low",
      );
      await chooseLiveModel(page, "claude-opus-5-5");
      await expect(
        page.getByTestId("combined-model-selector").filter({ visible: true }),
      ).toContainText("Claude Opus 5.5");
      await selectThinking(page, "High");
      await sendLivePrompt(
        page,
        "Recover with another model",
        "Selected claude-opus-5-5; thinking high",
      );
      await page.screenshot({ path: testInfo.outputPath("switch-recovery.png") });
    } finally {
      await workspace.cleanup();
    }
  });
}
