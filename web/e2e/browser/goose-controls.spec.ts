import path from "node:path";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import {
  agentProfileRow,
  applyProfileFromPicker,
  createAgentProfileFromEmptyState,
  expectAgentProfile,
  openAgentProfileSettings,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";
import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import {
  openAddProviderArea,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

async function addGoose(page: Page, scenario = ""): Promise<void> {
  const command = [process.execPath, path.resolve("e2e/fixtures/goose-controls.mjs")];
  if (scenario) command.push(scenario);
  let bound = false;
  // Substitute only the executable, before the daemon can launch the real Goose CLI.
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      if (
        envelope.type === "session" &&
        envelope.message?.type === "daemon.config.set.request" &&
        envelope.message.config?.providers?.goose
      ) {
        expect(envelope.message.config.providers.goose.command).toEqual(["goose", "acp"]);
        envelope.message.config.providers.goose.command = command;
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
  await openAddProviderArea(page);
  await page.getByRole("textbox", { name: "Search providers" }).fill("goose");
  await page.getByRole("button", { name: "Add goose", exact: true }).click();
  await expect.poll(() => bound).toBe(true);
  await expect(page.getByRole("button", { name: "Remove goose", exact: true })).toBeVisible({
    timeout: 30_000,
  });
}

async function openModels(page: Page): Promise<void> {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  await expect(page.getByTestId("combobox-desktop-container")).toBeVisible();
}

async function expectGooseModelSelected(
  page: Page,
  modelId: string,
  selected: "true" | "false",
): Promise<void> {
  const row = page.getByTestId(`model-row-goose-${modelId}`);
  await expect(async () => {
    if (!(await row.isVisible().catch(() => false))) {
      const provider = page.getByTestId("model-provider-goose");
      if (await provider.isVisible().catch(() => false)) await provider.click();
      else if (
        !(await page
          .getByTestId("combobox-desktop-container")
          .isVisible()
          .catch(() => false))
      ) {
        await openModels(page);
      }
    }
    await expect(row).toHaveAttribute("aria-selected", selected, { timeout: 1_500 });
  }).toPass({ timeout: 15_000 });
}

async function sendPrompt(page: Page, selection: string): Promise<void> {
  const replies = page.getByText(selection, { exact: true });
  const previousCount = await replies.count();
  const composer = page
    .getByRole("textbox", { name: "Message agent...", exact: true })
    .filter({ visible: true });
  await composer.fill("Report the native backend and model");
  await composer.press("Enter");
  await expect(replies).toHaveCount(previousCount + 1, { timeout: 30_000 });
}

test.afterEach(async () => {
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "goose-cleanup",
  });
  try {
    await connection.patchDaemonConfig({ removeProviders: ["goose"], agentProfiles: [] });
  } finally {
    await connection.close();
  }
});

test("Goose discovers qualified models and applies conflicting native names to their backend", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  await addGoose(page);
  const workspace = await seedWorkspace({ repoPrefix: "goose-qualified-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openModels(page);
    await page.getByTestId("model-provider-goose").click();
    await expect(page.locator('[data-testid^="model-row-goose-"]')).toHaveCount(3);
    await expect(page.getByTestId("model-row-goose-direct/shared")).toContainText("Direct shared");
    await expect(page.getByTestId("model-row-goose-gateway/shared")).toContainText(
      "Gateway shared",
    );
    await page.screenshot({ path: testInfo.outputPath("qualified-models.png") });
    await page.getByTestId("model-row-goose-gateway/shared").click();
    await submitDraftAgent(page, "Report native selection");
    await expect(page.getByText("Selected gateway/shared", { exact: true })).toBeVisible({
      timeout: 30_000,
    });
    await openModels(page);
    await page.getByTestId("model-row-goose-gateway/vendor/nested/model").click();
    await sendPrompt(page, "Selected gateway/vendor/nested/model");
    await openModels(page);
    await page.getByTestId("model-row-goose-direct/shared").click();
    await sendPrompt(page, "Selected direct/shared");
    await page.screenshot({ path: testInfo.outputPath("native-selections.png") });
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

test("Goose qualified Agent profiles survive editing and apply to draft and live controls", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  await addGoose(page);
  await openAgentProfileSettings(page);
  await createAgentProfileFromEmptyState(page, {
    name: "Gateway nested",
    provider: "goose",
    model: "Nested model",
  });
  await expectAgentProfile(page, { name: "Gateway nested", tags: ["Nested model"] });
  await agentProfileRow(page, "Gateway nested").click();
  const editor = page.locator(
    '[data-testid="agent-profile-drawer"], [data-testid="agent-profile-edit-modal"]',
  );
  await expect(editor.getByTestId("agent-profile-model-trigger")).toContainText("Nested model");
  await page.screenshot({ path: testInfo.outputPath("profile-editor.png") });
  await editor.getByRole("button", { name: "Cancel", exact: true }).click();
  const workspace = await seedWorkspace({ repoPrefix: "goose-profile-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openModels(page);
    await applyProfileFromPicker(page, "Gateway nested");
    await submitDraftAgent(page, "Use qualified profile");
    await expect(
      page.getByText("Selected gateway/vendor/nested/model", { exact: true }),
    ).toBeVisible({ timeout: 30_000 });
    await openModels(page);
    await page.getByTestId("model-row-goose-direct/shared").click();
    await sendPrompt(page, "Selected direct/shared");
    await openModels(page);
    await applyProfileFromPicker(page, "Gateway nested");
    await sendPrompt(page, "Selected gateway/vendor/nested/model");
    await page.screenshot({ path: testInfo.outputPath("profile-live.png") });
  } finally {
    await workspace.cleanup();
  }
});

for (const operation of ["model", "profile"]) {
  for (const scenario of ["reject", "unacknowledged"]) {
    test(`Goose exposes the accepted backend after ${operation} ${scenario} partial failure`, async ({
      page,
    }, testInfo) => {
      test.setTimeout(180_000);
      await addGoose(page, scenario);
      await seedAgentProfiles([
        {
          id: "goose-nested",
          name: "Gateway nested",
          provider: "goose",
          model: "gateway/vendor/nested/model",
        },
      ]);
      const workspace = await seedWorkspace({ repoPrefix: "goose-partial-" });
      try {
        await gotoWorkspace(page, workspace.workspaceId);
        await clickNewChat(page);
        await waitForDraftComposer(page);
        await openModels(page);
        await page.getByTestId("model-provider-goose").click();
        await page.getByTestId("model-row-goose-direct/shared").click();
        await submitDraftAgent(page, "Start direct backend");
        await expect(page.getByText("Selected direct/shared", { exact: true })).toBeVisible({
          timeout: 30_000,
        });
        await openModels(page);
        if (operation === "profile") await applyProfileFromPicker(page, "Gateway nested");
        else await page.getByTestId("model-row-goose-gateway/vendor/nested/model").click();
        await expect(page.getByText(/applied, but model.*was not confirmed/i)).toBeVisible();
        await expect(
          page.getByTestId("combined-model-selector").filter({ visible: true }),
        ).toContainText("Gateway shared");
        await openModels(page);
        await expectGooseModelSelected(page, "gateway/shared", "true");
        await expectGooseModelSelected(page, "gateway/vendor/nested/model", "false");
        await page.keyboard.press("Escape");
        await page.screenshot({ path: testInfo.outputPath("partial-failure.png") });
        await sendPrompt(page, "Selected gateway/shared");
        await openModels(page);
        await page.getByTestId("model-row-goose-direct/shared").click();
        await sendPrompt(page, "Selected direct/shared");
        await page.screenshot({ path: testInfo.outputPath("recovered.png") });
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
  }
}
