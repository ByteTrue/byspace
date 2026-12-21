import path from "node:path";
import { execFile } from "node:child_process";
import { mkdir } from "node:fs/promises";
import { promisify } from "node:util";
import { expect, test, type Page } from "../support/fixtures";
import {
  agentProfileRow,
  applyProfileFromPicker,
  openAgentProfileSettings,
  openModelPicker,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";

const fixtureDirectory = path.resolve("../.dev/bin");
await mkdir(fixtureDirectory, { recursive: true });
const fixtureBinary = path.join(
  fixtureDirectory,
  process.platform === "win32" ? "draft-profile-claude.exe" : "draft-profile-claude",
);
await promisify(execFile)(
  "go",
  ["build", "-o", fixtureBinary, "./e2e/fixtures/draft-profile-claude"],
  {
    env: { ...process.env, GOMAXPROCS: "3" },
  },
);
const command = [fixtureBinary];
const provider = {
  extends: "claude",
  enabled: true,
  command,
  models: [
    { id: "claude-opus-4-6", label: "Fixture Opus", description: "Fast capable" },
    { id: "claude-haiku-4-5", label: "Fixture Haiku", description: "No Fast control" },
  ],
};
test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        claude: { ...provider, label: "Fixture Claude" },
      },
    },
  },
});

interface CreatedDraft {
  provider: string;
  model: string;
  featureValues?: Record<string, unknown>;
}

async function chooseModel(page: Page, providerId: string, modelId: string): Promise<void> {
  await openModelPicker(page);
  await page.getByTestId(`model-provider-${providerId}`).click();
  await page.getByTestId(`model-row-${providerId}-${modelId}`).click();
}

async function applyProfile(page: Page, name: string): Promise<void> {
  await openModelPicker(page);
  await applyProfileFromPicker(page, name);
}

function editor(page: Page) {
  return page.locator(
    '[data-testid="agent-profile-drawer"], [data-testid="agent-profile-edit-modal"]',
  );
}

test("profile editor preserves opaque options and a cross-Provider profile reaches native creation", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  const profiles = await seedAgentProfiles([
    {
      id: "draft-off",
      name: "Draft off",
      provider: "mock",
      modeId: "load-test",
      model: "ten-second-stream",
      featureValues: { opaque_option: "A" },
    },
    {
      id: "draft-on",
      name: "Draft on",
      provider: "claude",
      modeId: "default",
      model: "claude-opus-4-6",
      featureValues: { fast_mode: true, opaque_option: "B" },
    },
  ]);
  const workspace = await seedWorkspace({ repoPrefix: "draft-profile-options-" });
  const creates: CreatedDraft[] = [];
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      if (envelope.message?.type === "create_agent_request") creates.push(envelope.message.config);
      server.send(raw);
    });
    server.onMessage((raw) => ws.send(raw));
  });
  try {
    await openAgentProfileSettings(page);
    await agentProfileRow(page, "Draft on").click();
    await expect(editor(page).getByTestId("agent-profile-feature-switch-fast_mode")).toBeChecked();
    await page.screenshot({ path: testInfo.outputPath("profile-fast.png") });
    await editor(page).getByTestId("agent-profile-save-button").click();
    await expect(editor(page)).toHaveCount(0);
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await applyProfile(page, "Draft off");
    await expect(
      page.getByTestId("combined-model-selector").filter({ visible: true }),
    ).toContainText("Ten second stream");
    await applyProfile(page, "Draft on");
    await expect(
      page.getByTestId("combined-model-selector").filter({ visible: true }),
    ).toContainText("Fixture Opus");
    await submitDraftAgent(page, "Use the saved cross-Provider profile");
    await expect(
      page.getByText("Fixture claude-opus-4-6; fast true", { exact: true }).first(),
    ).toBeVisible();
    expect(creates).toHaveLength(1);
    expect(creates[0]).toMatchObject({
      provider: "claude",
      featureValues: { fast_mode: true, opaque_option: "B" },
    });
    await page.screenshot({ path: testInfo.outputPath("profile-created.png") });

    await clickNewChat(page);
    await waitForDraftComposer(page);
    await applyProfile(page, "Draft on");
    await chooseModel(page, "mock", "ten-second-stream");
    await submitDraftAgent(page, "Manual Provider starts clean");
    expect(creates).toHaveLength(2);
    expect(creates[1].provider).toBe("mock");
    expect(creates[1].featureValues).toBeUndefined();
  } catch (error) {
    await testInfo.attach("before-cleanup", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await workspace.cleanup();
    await profiles.restore();
  }
});

test("lost draft controls return without a late model response overwriting them", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  const profiles = await seedAgentProfiles([
    {
      id: "draft-on",
      name: "Draft on",
      provider: "claude",
      modeId: "default",
      model: "claude-opus-4-6",
      featureValues: { fast_mode: true, opaque_option: "B" },
    },
  ]);
  const workspace = await seedWorkspace({ repoPrefix: "draft-lost-controls-" });
  const creates: CreatedDraft[] = [];
  let delayedRequest = "";
  const delayed: { release: (() => void) | null } = { release: null };
  let holdHaiku = false;
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      const message = envelope.message;
      if (message?.type === "create_agent_request") creates.push(message.config);
      if (
        holdHaiku &&
        message?.type === "list_provider_features_request" &&
        message.draftConfig?.model === "claude-haiku-4-5"
      )
        delayedRequest = message.requestId;
      server.send(raw);
    });
    server.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      if (delayedRequest && envelope.message?.payload?.requestId === delayedRequest)
        delayed.release = () => ws.send(raw);
      else ws.send(raw);
    });
  });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await applyProfile(page, "Draft on");
    await expect(
      page.getByTestId("agent-feature-fast_mode").filter({ visible: true }),
    ).toBeVisible();
    await chooseModel(page, "claude", "claude-haiku-4-5");
    await expect(page.getByTestId("agent-feature-fast_mode").filter({ visible: true })).toHaveCount(
      0,
    );
    await submitDraftAgent(page, "No unsupported Fast option");
    await expect(
      page.getByText("Fixture claude-haiku-4-5; fast false", { exact: true }).first(),
    ).toBeVisible();
    expect(creates[0].featureValues).toEqual({ opaque_option: "B" });

    await clickNewChat(page);
    await waitForDraftComposer(page);
    await applyProfile(page, "Draft on");
    await chooseModel(page, "claude", "claude-haiku-4-5");
    await expect(page.getByTestId("agent-feature-fast_mode").filter({ visible: true })).toHaveCount(
      0,
    );
    await chooseModel(page, "claude", "claude-opus-4-6");
    await expect(
      page.getByTestId("agent-feature-fast_mode").filter({ visible: true }),
    ).toBeVisible();
    // Reload clears the query cache so Haiku produces a real in-flight response.
    holdHaiku = true;
    await page.reload();
    await waitForDraftComposer(page);
    await applyProfile(page, "Draft on");
    await page.getByTestId("agent-feature-fast_mode").filter({ visible: true }).click();
    await chooseModel(page, "claude", "claude-haiku-4-5");
    await expect.poll(() => delayed.release !== null).toBe(true);
    await chooseModel(page, "claude", "claude-opus-4-6");
    await expect(
      page.getByTestId("agent-feature-fast_mode").filter({ visible: true }),
    ).toBeVisible();
    const sendDelayed = delayed.release;
    if (!sendDelayed) throw new Error("Missing real delayed feature response");
    sendDelayed();
    await expect(
      page.getByTestId("agent-feature-fast_mode").filter({ visible: true }),
    ).toBeVisible();
    await submitDraftAgent(page, "The user edit survives a stale response");
    await expect(
      page.getByText("Fixture claude-opus-4-6; fast false", { exact: true }).first(),
    ).toBeVisible();
    expect(creates[1].featureValues).toEqual({ fast_mode: false, opaque_option: "B" });
    await page.screenshot({ path: testInfo.outputPath("restored-controls.png") });
  } catch (error) {
    await testInfo.attach("before-cleanup", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    delayed.release?.();
    await workspace.cleanup();
    await profiles.restore();
  }
});
