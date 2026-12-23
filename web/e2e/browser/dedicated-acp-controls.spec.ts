import { expect, type Page } from "../support/fixtures";
import {
  addProvider,
  dedicatedTest as test,
  providerLabels,
  type Provider,
} from "../support/helpers/dedicated-provider-controls";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import {
  agentProfileRow,
  applyProfileFromPicker,
  createAgentProfileFromEmptyState,
  expectAgentProfile,
  openAgentProfileSettings,
} from "../support/helpers/agent-profiles";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

test.describe.configure({ timeout: 180_000 });

test.use({
  actionTimeout: 15_000,
  e2eWorkerIsolation: "dedicated-acp-controls",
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

test.afterEach(async ({ page }, testInfo) => {
  if (testInfo.status !== testInfo.expectedStatus) {
    await testInfo.attach("failure-ui", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
  }
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "dedicated-cleanup",
  });
  try {
    await connection.patchDaemonConfig({
      removeProviders: [...Object.keys(providerLabels), "derived-omp"],
      agentProfiles: [],
    });
  } finally {
    await connection.close();
  }
});

async function chooseModel(page: Page, provider: Provider, model: string): Promise<void> {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  await page.getByTestId(`model-provider-${provider}`).click();
  await page.getByTestId(`model-row-${provider}-${model}`).click();
}

async function chooseFeature(page: Page, feature: string, label: string): Promise<void> {
  await page.getByTestId(`agent-feature-${feature}`).filter({ visible: true }).click();
  await page
    .getByTestId("combobox-desktop-container")
    .getByRole("option", { name: label, exact: true })
    .click();
}

async function chooseMode(page: Page, label: string): Promise<void> {
  await page
    .getByRole("button", { name: /Select agent mode/ })
    .filter({ visible: true })
    .click();
  await page
    .getByTestId("combobox-desktop-container")
    .getByRole("option", { name: label, exact: true })
    .click();
}

async function sendLive(page: Page, expected: string): Promise<void> {
  const composer = page
    .getByRole("textbox", { name: "Message agent...", exact: true })
    .filter({ visible: true });
  const replies = page.getByText(expected, { exact: true });
  const count = await replies.count();
  await composer.fill("Report native settings");
  await composer.press("Enter");
  await expect(replies).toHaveCount(count + 1, { timeout: 30_000 });
}

test("Copilot resets custom agent to Default and toggles Allow All through the native controls", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  await addProvider(page, "copilot");
  await openAgentProfileSettings(page);
  await createAgentProfileFromEmptyState(page, {
    name: "Copilot reviewer",
    provider: "GitHub Copilot CLI",
    model: "Standard",
    mode: "Agent",
  });
  await agentProfileRow(page, "Copilot reviewer").click();
  await page.getByTestId("agent-profile-feature-trigger-agent").click();
  await expect(page.getByTestId("combobox-desktop-container").getByRole("option")).toHaveText([
    "Reviewer",
    "Default",
  ]);
  await page
    .getByTestId("combobox-desktop-container")
    .getByRole("option", { name: "Reviewer", exact: true })
    .click();
  await page.getByTestId("agent-profile-save-button").click();
  await expect(page.getByTestId("agent-profile-edit-modal")).toHaveCount(0);
  await expectAgentProfile(page, { name: "Copilot reviewer", tags: ["Standard"] });
  await agentProfileRow(page, "Copilot reviewer").click();
  await expect(page.getByTestId("agent-profile-feature-trigger-agent")).toContainText("Reviewer");
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await page.screenshot({ path: testInfo.outputPath("copilot-profile.png") });
  const workspace = await seedWorkspace({ repoPrefix: "copilot-controls-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
    await applyProfileFromPicker(page, "Copilot reviewer");
    await submitDraftAgent(page, "Report reviewer");
    await expect(
      page.getByText(
        "Selected copilot/standard; agent reviewer; fast off; mode https://agentclientprotocol.com/protocol/session-modes#agent; allow off; thinking none",
        { exact: true },
      ),
    ).toBeVisible();
    await chooseFeature(page, "agent", "Default");
    await sendLive(
      page,
      "Selected copilot/standard; agent default; fast off; mode https://agentclientprotocol.com/protocol/session-modes#agent; allow off; thinking none",
    );
    await chooseMode(page, "Allow all");
    await sendLive(
      page,
      "Selected copilot/standard; agent default; fast off; mode https://agentclientprotocol.com/protocol/session-modes#agent; allow on; thinking none",
    );
    await page.screenshot({ path: testInfo.outputPath("copilot-allow-all.png") });
    await chooseMode(page, "Plan");
    await sendLive(
      page,
      "Selected copilot/standard; agent default; fast off; mode https://agentclientprotocol.com/protocol/session-modes#plan; allow off; thinking none",
    );
    await page.screenshot({ path: testInfo.outputPath("copilot-reset-plan.png") });
  } catch (error) {
    await testInfo.attach("before-cleanup", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
  }
});

for (const scenario of ["success", "reject"]) {
  test(`Cursor Fast ${scenario || "success"} keeps native state visible`, async ({
    page,
  }, testInfo) => {
    await addProvider(page, "cursor", scenario);
    const workspace = await seedWorkspace({ repoPrefix: "cursor-controls-" });
    try {
      await gotoWorkspace(page, workspace.workspaceId);
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await chooseModel(page, "cursor", "standard");
      await chooseFeature(page, "fast", "On");
      await submitDraftAgent(page, "Report Fast");
      const confirmed =
        "Selected cursor/standard; agent default; fast on; mode agent; allow off; thinking none";
      await expect(page.getByText(confirmed, { exact: true })).toBeVisible();
      await chooseFeature(page, "fast", "Off");
      if (scenario === "reject") {
        await expect(page.getByText(/Fast is temporarily unavailable/)).toBeVisible();
        await expect(
          page.getByTestId("agent-feature-fast").filter({ visible: true }),
        ).toContainText("On");
        await sendLive(page, confirmed);
      } else {
        await sendLive(
          page,
          "Selected cursor/standard; agent default; fast off; mode agent; allow off; thinking none",
        );
      }
      await page.screenshot({
        path: testInfo.outputPath(`cursor-fast-${scenario || "success"}.png`),
      });
    } catch (error) {
      await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
      throw error;
    } finally {
      await workspace.cleanup();
    }
  });
}

test("Cursor missing extension shows actionable update error in the model picker", async ({
  page,
}, testInfo) => {
  await addProvider(page, "cursor", "old-cli");
  const workspace = await seedWorkspace({ repoPrefix: "cursor-error-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
    await page.getByTestId("model-provider-cursor").click();
    await expect(page.getByText(/Update Cursor CLI:.*cursor\/list_available_models/)).toBeVisible();
    await expect(page.getByRole("button", { name: "Retry", exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("cursor-upgrade-error.png") });
  } finally {
    await workspace.cleanup();
  }
});

test("Kimi scopes efforts to the selected model in draft and live controls", async ({
  page,
}, testInfo) => {
  await addProvider(page, "kimi");
  const workspace = await seedWorkspace({ repoPrefix: "kimi-controls-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await chooseModel(page, "kimi", "standard");
    await expect(page.getByTestId("agent-thinking-selector").filter({ visible: true })).toHaveCount(
      0,
    );
    await chooseModel(page, "kimi", "reasoner");
    await page.getByTestId("agent-thinking-selector").filter({ visible: true }).click();
    const menu = page.getByTestId("combobox-desktop-container");
    await expect(menu.getByRole("option")).toHaveText(["Low", "High"]);
    await menu.getByRole("option", { name: "High", exact: true }).click();
    await submitDraftAgent(page, "Report effort");
    await expect(
      page.getByText(
        "Selected kimi/reasoner; agent default; fast off; mode agent; allow off; thinking high",
        { exact: true },
      ),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("kimi-high.png") });
    await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
    await page.getByTestId("model-row-kimi-standard").click();
    await expect(page.getByTestId("agent-thinking-selector").filter({ visible: true })).toHaveCount(
      0,
    );
    await sendLive(
      page,
      "Selected kimi/standard; agent default; fast off; mode agent; allow off; thinking none",
    );
    await page.screenshot({ path: testInfo.outputPath("kimi-no-effort.png") });
  } catch (error) {
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
  }
});

for (const provider of ["kiro", "traecli"] as const) {
  test(`${provider} delayed inventory reaches draft and live slash autocomplete`, async ({
    page,
  }, testInfo) => {
    await addProvider(page, provider);
    const workspace = await seedWorkspace({ repoPrefix: `${provider}-commands-` });
    try {
      await gotoWorkspace(page, workspace.workspaceId);
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await chooseModel(page, provider, "standard");
      const composer = page
        .getByRole("textbox", { name: "Message agent...", exact: true })
        .filter({ visible: true });
      await composer.fill("/ins");
      await expect(page.getByText("/inspect", { exact: true }).last()).toBeVisible({
        timeout: 30_000,
      });
      await page.screenshot({ path: testInfo.outputPath(`${provider}-draft-commands.png`) });
      await composer.fill("");
      await submitDraftAgent(page, "Start native commands");
      await expect(
        page.getByText(
          `Selected ${provider}/standard; agent default; fast off; mode agent; allow off; thinking none`,
          { exact: true },
        ),
      ).toBeVisible();
      await composer.fill("/ins");
      await expect(page.getByText("/inspect", { exact: true }).last()).toBeVisible({
        timeout: 30_000,
      });
      await page.screenshot({ path: testInfo.outputPath(`${provider}-live-commands.png`) });
      if (provider === "kiro") {
        await composer.fill("/rev");
        await expect(page.getByText("/review", { exact: true }).last()).toBeVisible();
        await expect(
          page.getByLabel("Suggestions").getByText("Controlled review skill", { exact: true }),
        ).toBeVisible();
      }
    } catch (error) {
      await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
      throw error;
    } finally {
      await workspace.cleanup();
    }
  });
}
