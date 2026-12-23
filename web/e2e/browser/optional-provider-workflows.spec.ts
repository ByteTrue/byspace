import path from "node:path";
import { mkdir, writeFile, readFile } from "node:fs/promises";
import { existsSync } from "node:fs";
import { z } from "zod";
import { expect, test, type Page } from "../support/fixtures";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import {
  openAddProviderArea,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { choosePermissionAction, expectPermissionActions } from "../support/helpers/permissions";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  expectWorkspaceAgentConfiguration,
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

test.use({
  actionTimeout: 15_000,
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        claude: { enabled: false },
        codex: { enabled: false },
        opencode: { enabled: false },
        pi: { enabled: false },
      },
    },
  },
});

test.afterEach(async () => {
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "optional-cleanup",
  });
  try {
    await connection.patchDaemonConfig({
      removeProviders: ["fx", "hermes", "hoplite", "mistral-vibe"],
    });
  } finally {
    await connection.close();
  }
});

interface OptionalProvider {
  id: string;
  title: string;
  command: string[];
  installLink: string;
  updateLink?: string;
}

async function addProvider(page: Page, provider: OptionalProvider): Promise<void> {
  const nativeLog = test.info().outputPath("native.jsonl");
  await mkdir(path.dirname(nativeLog), { recursive: true });
  const command = [
    process.execPath,
    path.resolve("e2e/fixtures/optional-provider-workflows.mjs"),
    provider.id,
    nativeLog,
  ];
  let bound = false;
  // Replace only the native executable in the outgoing catalog Add request. No fake responses,
  // internal component mocks or installed optional CLIs enter this browser/daemon workflow.
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      const config = envelope.message?.config?.providers?.[provider.id];
      if (
        envelope.type === "session" &&
        envelope.message?.type === "set_daemon_config_request" &&
        config
      ) {
        expect(config.command).toEqual(provider.command);
        config.command = command;
        bound = true;
        server.send(JSON.stringify(envelope));
      } else server.send(raw);
    });
    server.onMessage((raw) => ws.send(raw));
  });
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  await expect(
    page.getByRole("button", { name: `Remove ${provider.title}`, exact: true }),
  ).toHaveCount(0);
  await openAddProviderArea(page);
  await page.getByRole("textbox", { name: "Search providers" }).fill(provider.title);
  await expect(
    page.getByRole("link", { name: `${provider.title} install instructions`, exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole("link", { name: `${provider.title} install instructions`, exact: true }),
  ).toHaveAttribute("href", provider.installLink);
  if (provider.updateLink) {
    await expect(
      page.getByRole("link", { name: `${provider.title} update instructions`, exact: true }),
    ).toHaveAttribute("href", provider.updateLink);
  }
  await page.getByRole("button", { name: `Add ${provider.title}`, exact: true }).click();
  await expect.poll(() => bound).toBe(true);
  await expect(
    page.getByRole("button", { name: `Remove ${provider.title}`, exact: true }),
  ).toBeVisible({ timeout: 30_000 });
}

async function selectProviderModel(page: Page, provider: string, model: string): Promise<void> {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  await page.getByTestId(`model-provider-${provider}`).click();
  await page.getByTestId(`model-row-${provider}-${model}`).click({ timeout: 45_000 });
}

async function selectMode(page: Page, label: string): Promise<void> {
  await page.getByTestId("mode-control").filter({ visible: true }).click();
  await page.getByRole("option", { name: label, exact: true }).click();
}

async function sendLivePrompt(page: Page, prompt: string): Promise<void> {
  const composer = page
    .getByRole("textbox", { name: "Message agent...", exact: true })
    .filter({ visible: true });
  await composer.fill(prompt);
  await composer.press("Enter");
}

test("Hermes synthetic Full access uses native ask and retains shell commands after updates", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await addProvider(page, {
    id: "hermes",
    title: "Hermes",
    command: ["hermes", "acp"],
    installLink: "https://hermes-agent.nousresearch.com/docs/user-guide/features/acp",
  });
  const workspace = await seedWorkspace({ repoPrefix: "hermes-acceptance-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await selectProviderModel(page, "hermes", "fixture-model");
    await selectMode(page, "Full access");
    await submitDraftAgent(page, "Show synthetic Hermes shell");
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "hermes",
      model: "fixture-model",
      modeId: "full-access",
    });
    await expect(
      page.getByText("Hermes native policy ask; permission yes", { exact: true }),
    ).toBeVisible();
    await expect(page.getByTestId("permission-request-question")).toHaveCount(0);
    await expect(page.getByTestId("mode-control").filter({ visible: true })).toContainText(
      "Full access",
    );
    await page.getByTestId("tool-call-badge").filter({ hasText: "git status" }).first().click();
    await expect(
      page.getByText("git status && git diff && pwd", { exact: false }).last(),
    ).toBeVisible();
    await expect(page.getByText("Synthetic terminal result", { exact: false })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("hermes-full-access-shell.png") });
    await selectMode(page, "Ask");
    await sendLivePrompt(page, "Ask for the synthetic read");
    await expectPermissionActions(page, ["Allow", "Deny"]);
    await page.screenshot({ path: testInfo.outputPath("hermes-ask-permission.png") });
    await choosePermissionAction(page, "Deny");
    await expect(
      page.getByText("Hermes native policy ask; permission no", { exact: true }),
    ).toBeVisible();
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

test("Hoplite only discovers in the selected workspace and updates one provisioning row", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await addProvider(page, {
    id: "hoplite",
    title: "Hoplite",
    command: ["hoplite", "acp"],
    installLink: "https://hoplite.sh/docs/cli#install",
    updateLink: "https://hoplite.sh/docs/cli#upgrade",
  });
  const nativeLog = testInfo.outputPath("native.jsonl");
  expect(existsSync(nativeLog)).toBe(false);
  const workspace = await seedWorkspace({ repoPrefix: "hoplite-acceptance-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await selectProviderModel(page, "hoplite", "fixture-model");
    const requests = (await readFile(nativeLog, "utf8"))
      .trim()
      .split("\n")
      .map((line) =>
        z
          .object({
            method: z.string(),
            params: z.object({ cwd: z.string().optional() }).optional(),
          })
          .parse(JSON.parse(line)),
      );
    const workspaces = requests
      .filter((request) => request.method === "session/new")
      .map((request) => path.resolve(z.string().parse(request.params?.cwd)));
    expect(workspaces.length).toBeGreaterThan(0);
    expect(new Set(workspaces)).toEqual(new Set([workspace.repoPath]));
    await submitDraftAgent(page, "Provision a synthetic workspace");
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "hoplite",
      model: "fixture-model",
      modeId: null,
    });
    const phase = page.getByTestId("tool-call-badge");
    await expect(phase).toHaveCount(1);
    await expect(phase).toContainText("Cloning repository");
    await page.screenshot({ path: testInfo.outputPath("hoplite-cloning.png") });
    await writeFile(`${nativeLog}.configure`, "");
    await expect(phase).toHaveCount(1);
    await expect(phase).toContainText("Configuring workspace");
    await page.screenshot({ path: testInfo.outputPath("hoplite-configuring.png") });
    await writeFile(`${nativeLog}.ready`, "");
    await expect(phase).toHaveCount(1);
    await expect(phase).toContainText("Workspace ready");
    await expect(
      page.getByText("Synthetic Hoplite workspace ready", { exact: true }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("hoplite-ready.png") });
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
  }
});

const nativeRequestSchema = z.object({
  method: z.string(),
  params: z.object({ cwd: z.string().optional() }).optional(),
});

async function nativeRequests() {
  const raw = await readFile(test.info().outputPath("native.jsonl"), "utf8");
  return raw
    .trim()
    .split("\n")
    .map((line) => nativeRequestSchema.parse(JSON.parse(line)));
}

async function expectThinking(page: Page, labels: string[]): Promise<void> {
  await page.getByTestId("agent-thinking-selector").filter({ visible: true }).click();
  await expect(page.getByTestId("combobox-desktop-container").getByRole("option")).toHaveText(
    labels,
  );
  await page.keyboard.press("Escape");
}

async function selectLiveModel(page: Page, model: string): Promise<void> {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  await page.getByTestId(`model-row-mistral-vibe-${model}`).click();
}

async function addVibe(page: Page): Promise<void> {
  await addProvider(page, {
    id: "mistral-vibe",
    title: "Mistral Vibe",
    command: ["vibe-acp"],
    installLink: "https://github.com/mistralai/mistral-vibe",
  });
}

test("Vibe exposes native commands versus inline skills and model-local thinking in draft and live controls", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  await addVibe(page);
  const workspace = await seedWorkspace({ repoPrefix: "vibe-controls-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await selectProviderModel(page, "mistral-vibe", "devstral-2");
    await expectThinking(page, ["Low", "High", "Max"]);
    await selectProviderModel(page, "mistral-vibe", "devstral-small");
    await expectThinking(page, ["Off", "High"]);
    await selectProviderModel(page, "mistral-vibe", "plain");
    await expect(page.getByTestId("agent-thinking-selector").filter({ visible: true })).toHaveCount(
      0,
    );
    await selectMode(page, "Auto-approve");
    const composer = page
      .getByRole("textbox", { name: "Message agent...", exact: true })
      .filter({ visible: true });
    await composer.fill("/");
    const commands = page.getByTestId("composer-autocomplete-popover");
    await expect(commands.getByRole("option", { name: /^\/compact / })).toBeVisible();
    await expect(commands.getByRole("option", { name: /^\/custom-review / })).toBeVisible();
    await composer.fill("Use /");
    await expect(commands.getByRole("option", { name: /^\/custom-review / })).toBeVisible();
    await expect(commands.getByRole("option", { name: /^\/compact / })).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("vibe-inline-skill.png") });
    await composer.fill("");
    await submitDraftAgent(page, "Start Vibe without thinking");
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "mistral-vibe",
      model: "plain",
      modeId: "auto-approve",
    });
    await expect(
      page.getByText("Vibe selected plain; thinking none; mode auto-approve", { exact: true }),
    ).toBeVisible();
    await expect(page.getByTestId("agent-thinking-selector").filter({ visible: true })).toHaveCount(
      0,
    );
    await selectLiveModel(page, "devstral-small");
    await expectThinking(page, ["Off", "High"]);
    await page.getByTestId("agent-thinking-selector").filter({ visible: true }).click();
    await page.getByRole("option", { name: "High", exact: true }).click();
    await sendLivePrompt(page, "Verify live model-specific thinking");
    await expect(
      page.getByText("Vibe selected devstral-small; thinking high; mode auto-approve", {
        exact: true,
      }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("vibe-live-high.png") });
    await selectLiveModel(page, "plain");
    await expect(page.getByTestId("agent-thinking-selector").filter({ visible: true })).toHaveCount(
      0,
    );
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
  }
});

test("Vibe keeps startup pending until the native command inventory arrives", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await addVibe(page);
  const workspace = await seedWorkspace({ repoPrefix: "vibe-inventory-" });
  const nativeLog = testInfo.outputPath("native.jsonl");
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await selectProviderModel(page, "mistral-vibe", "plain");
    await selectMode(page, "Auto-approve");
    const sessionCount = (await nativeRequests()).filter(
      (request) => request.method === "session/new",
    ).length;
    await writeFile(`${nativeLog}.hold`, "");
    await sendLivePrompt(page, "Wait for native inventory");
    await expect
      .poll(
        async () =>
          (await nativeRequests()).filter((request) => request.method === "session/new").length,
      )
      .toBeGreaterThan(sessionCount);
    expect(
      (await nativeRequests()).filter((request) => request.method === "session/prompt"),
    ).toEqual([]);
    await expect(
      page.getByRole("button", { name: "Send message", exact: true }).filter({ visible: true }),
    ).toBeDisabled();
    await expect(
      page.getByText("Vibe selected plain; thinking none; mode auto-approve", { exact: true }),
    ).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("vibe-inventory-pending.png") });
    await writeFile(`${nativeLog}.inventory`, "");
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "mistral-vibe",
      model: "plain",
      modeId: "auto-approve",
    });
    await expect(
      page.getByText("Wait for native inventory", { exact: true }).first(),
    ).toBeVisible();
    await expect(
      page.getByText("Vibe selected plain; thinking none; mode auto-approve", { exact: true }),
    ).toBeVisible();
    const composer = page
      .getByRole("textbox", { name: "Message agent...", exact: true })
      .filter({ visible: true });
    await composer.fill("/");
    await expect(
      page
        .getByTestId("composer-autocomplete-popover")
        .getByRole("option", { name: /^\/custom-review / }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("vibe-inventory-ready.png") });
    await composer.fill("");
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await writeFile(`${nativeLog}.inventory`, "");
    await workspace.cleanup();
  }
});

test("Vibe permission review preserves streamed shell details and the authoritative final output", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await addVibe(page);
  const workspace = await seedWorkspace({ repoPrefix: "vibe-permission-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await selectProviderModel(page, "mistral-vibe", "devstral-2");
    await selectMode(page, "Ask");
    await submitDraftAgent(page, "Review synthetic Vibe shell");
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "mistral-vibe",
      model: "devstral-2",
      modeId: "ask",
    });
    await expectPermissionActions(page, ["Run once", "Always allow", "Cancel"]);
    await page.getByTestId("tool-call-badge").filter({ hasText: "printf lines" }).click();
    await expect(page.getByText("line1\nline2", { exact: false }).first()).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("vibe-permission-stream.png") });
    await choosePermissionAction(page, "Run once");
    await expect(
      page.getByText("Vibe selected devstral-2; thinking max; mode ask; permission once", {
        exact: true,
      }),
    ).toBeVisible();
    await expect(page.getByText("final stdout", { exact: false }).first()).toBeVisible();
    await expect(page.getByText("final stderr", { exact: false }).first()).toBeVisible();
    await expect(page.getByText("line1", { exact: false })).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("vibe-final-output.png") });
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
  }
});

test("FX opt-in native writes and replacement edit arguments reach the tool detail UI", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await addProvider(page, {
    id: "fx",
    title: "fx",
    command: ["fx", "acp"],
    installLink: "https://fx.sh/docs/getting-started/installation",
  });
  const workspace = await seedWorkspace({ repoPrefix: "fx-acceptance-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await selectProviderModel(page, "fx", "fixture-model");
    await submitDraftAgent(page, "Show synthetic file tools");
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "fx",
      model: "fixture-model",
      modeId: null,
    });
    await expect(page.getByText("Synthetic FX completed", { exact: true })).toBeVisible();
    await page.getByTestId("tool-call-badge").filter({ hasText: "hello.txt" }).click();
    await expect(
      page.getByText("Written by the synthetic FX tool", { exact: false }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("fx-write.png") });
    await page.getByTestId("tool-call-badge").filter({ hasText: "hello.txt" }).click();
    await page.getByTestId("tool-call-badge").filter({ hasText: "a.ts" }).click();
    await expect(page.getByText("intermediate value", { exact: false })).toBeVisible();
    await expect(page.getByText("final value", { exact: false })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("fx-edit.png") });
  } finally {
    await workspace.cleanup();
  }
});
