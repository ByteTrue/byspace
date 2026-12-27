import path from "node:path";
import { execFile } from "node:child_process";
import { mkdir, writeFile } from "node:fs/promises";
import { promisify } from "node:util";
import { z } from "zod";
import type { AgentProfile } from "@/protocol/messages";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { openAgentProfileForm } from "@/agent-profiles/internal/profile-form-model";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { expect, test, type Page } from "../support/fixtures";
import {
  agentProfileRow,
  applyProfileFromPicker,
  expectHostAgentProfiles,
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
const fixtureConfigDirectory = path.resolve("../.dev/fixtures/draft-profile-claude");
await mkdir(fixtureConfigDirectory, { recursive: true });
await mkdir(fixtureDirectory, { recursive: true });
const fixtureBinary = path.join(
  fixtureDirectory,
  process.platform === "win32" ? "draft-profile-claude.exe" : "draft-profile-claude",
);
await promisify(execFile)(
  "go",
  ["build", "-p", "1", "-o", fixtureBinary, "./e2e/fixtures/draft-profile-claude"],
  {
    env: { ...process.env, GOMAXPROCS: "2" },
  },
);
const command = [fixtureBinary];
const provider = {
  extends: "claude",
  enabled: true,
  command,
  env: { CLAUDE_CONFIG_DIR: fixtureConfigDirectory },
};
test.use({
  e2eDaemonEnvironment: { CLAUDE_CONFIG_DIR: fixtureConfigDirectory },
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
  thinkingOptionId?: string;
  featureValues?: Record<string, unknown>;
}

async function chooseModel(page: Page, providerId: string, modelId: string): Promise<void> {
  await openModelPicker(page);
  await page.getByTestId(`model-provider-${providerId}`).click();
  await page.getByTestId(`model-row-${providerId}-${modelId}`).click();
}

async function savedProfileFeatureValues(
  profileId: string,
): Promise<Record<string, unknown> | undefined> {
  const connection = await connectToDaemon<
    Pick<DaemonConnection, "connect" | "getDaemonConfig" | "close">
  >({
    connectionIdPrefix: "draft-profile-features",
  });
  try {
    const config = (await connection.getDaemonConfig()).config;
    return config.agentProfiles?.find((profile) => profile.id === profileId)?.featureValues;
  } finally {
    await connection.close();
  }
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
      featureValues: { fast_mode: true },
    },
  ]);
  const workspace = await seedWorkspace({ repoPrefix: "draft-profile-options-" });
  const creates: CreatedDraft[] = [];
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      if (envelope.message?.type === "agent.create.request") creates.push(envelope.message.config);
      server.send(raw);
    });
    server.onMessage((raw) => ws.send(raw));
  });
  try {
    await openAgentProfileSettings(page);
    await agentProfileRow(page, "Draft on").click();
    await expect(editor(page).getByTestId("agent-profile-feature-switch-fast_mode")).toBeChecked();
    await page.screenshot({ path: testInfo.outputPath("profile-fast.png") });
    await expect(editor(page).getByTestId("agent-profile-save-button")).toBeVisible();
    await editor(page).getByTestId("agent-profile-save-button").click();
    await expect(editor(page)).toHaveCount(0);
    // The profile editor round-trips the full list, so an opaque option on another profile
    // stays intact even though it is not a launchable provider control.
    expect(await savedProfileFeatureValues("draft-off")).toEqual({ opaque_option: "A" });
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
    ).toContainText("Opus 4.6");
    await submitDraftAgent(page, "Use the saved cross-Provider profile");
    await expect(
      page.getByText("Fixture claude-opus-4-6; fast true", { exact: true }).first(),
    ).toBeVisible();
    expect(creates).toHaveLength(1);
    expect(creates[0]).toMatchObject({
      provider: "claude",
      featureValues: { fast_mode: true },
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

async function resetLegacyProfile(profile: AgentProfile): Promise<AgentProfile> {
  const connection = await connectToDaemon<
    Pick<DaemonConnection, "connect" | "getProvidersSnapshot" | "listProviderFeatures" | "close">
  >({ connectionIdPrefix: "ultracode-reset" });
  try {
    await expect
      .poll(async () => {
        const snapshot = await connection.getProvidersSnapshot();
        return snapshot.entries?.find((entry) => entry.provider === "claude")?.status;
      })
      .toBe("ready");
    const snapshot = await connection.getProvidersSnapshot();
    const form = openAgentProfileForm({ mode: "edit", profile, entries: snapshot.entries });
    const reply = await connection.listProviderFeatures({
      provider: "claude",
      cwd: process.cwd(),
      model: profile.model,
      thinkingOptionId: profile.thinkingOptionId,
    });
    form.applyFeatures(form.getState().featureRequestKey ?? "", reply.features ?? []);
    expect(form.getState().submitValue?.featureValues).toEqual({ ultracode: true });
    form.setFeatureValue("ultracode", null);
    const reset = form.getState().submitValue;
    expect(reset?.thinkingOptionId).toBe("xhigh");
    expect(reset?.featureValues).toBeUndefined();
    if (!reset) throw new Error("Reset profile cannot be submitted");
    return { ...reset, id: profile.id };
  } finally {
    await connection.close();
  }
}

test("legacy Ultracode profile Off, reset and On reach the native launch separately from effort", async ({
  page,
}, testInfo) => {
  test.setTimeout(240_000);
  const saved: AgentProfile[] = [
    {
      id: "ultra-reset",
      name: "Ultra reset",
      provider: "claude",
      model: "claude-opus-5-5",
      modeId: "default",
      thinkingOptionId: "ultracode",
    },
    {
      id: "ultra-off",
      name: "Ultra off",
      provider: "claude",
      model: "claude-opus-5-5",
      modeId: "default",
      thinkingOptionId: "ultracode",
    },
    {
      id: "ultra-on",
      name: "Ultra on",
      provider: "claude",
      model: "claude-opus-5-5",
      modeId: "default",
      thinkingOptionId: "ultracode",
    },
    {
      id: "ultra-draft",
      name: "Ultra draft",
      provider: "claude",
      model: "claude-opus-5-5",
      modeId: "default",
      thinkingOptionId: "ultracode",
    },
  ];
  // There is no reset button: exercise the same public form model action before the real save.
  saved[0] = await resetLegacyProfile(saved[0]);
  const profiles = await seedAgentProfiles(saved);
  const workspace = await seedWorkspace({ repoPrefix: "draft-ultracode-" });
  const creates: CreatedDraft[] = [];
  const launches: string[][] = [];
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      if (envelope.message?.type === "agent.create.request") creates.push(envelope.message.config);
      server.send(raw);
    });
    server.onMessage((raw) => ws.send(raw));
  });
  try {
    await openAgentProfileSettings(page);
    for (const [index, enabled] of [
      [1, false],
      [2, true],
    ] as const) {
      await agentProfileRow(page, saved[index].name).click();
      const toggle = editor(page).getByTestId("agent-profile-feature-switch-ultracode");
      await expect(toggle).toBeChecked();
      await toggle.click();
      if (enabled) await toggle.click();
      await expect(toggle).toBeChecked({ checked: enabled });
      await page.screenshot({ path: testInfo.outputPath(`profile-ultracode-${enabled}.png`) });
      await editor(page).getByTestId("agent-profile-save-button").click();
      await expect(editor(page)).toHaveCount(0);
      saved[index] = {
        ...saved[index],
        thinkingOptionId: "xhigh",
        tier: "standard",
        featureValues: { ultracode: enabled },
      };
    }
    await expectHostAgentProfiles(saved);
    await gotoWorkspace(page, workspace.workspaceId);
    const cases = [
      { name: "Ultra reset", expected: undefined, draftOff: false },
      { name: "Ultra off", expected: false, draftOff: false },
      { name: "Ultra on", expected: true, draftOff: false },
      { name: "Ultra draft", expected: false, draftOff: true },
    ];
    for (const [index, scenario] of cases.entries()) {
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await applyProfile(page, scenario.name);
      const toggle = page.getByTestId("agent-feature-ultracode").filter({ visible: true });
      await expect(toggle).toBeVisible();
      if (scenario.draftOff) await toggle.click();
      await submitDraftAgent(page, `Verify ${scenario.name}`);
      const prefix = `Native argv Verify ${scenario.name} `;
      const reply = page.getByText(prefix, { exact: false }).last();
      await expect(reply).toHaveText(/^Native argv .* \[.*\]$/s);
      await expect.poll(() => creates.length).toBe(index + 1);
      expect(creates[index].thinkingOptionId).toBe("xhigh");
      expect(creates[index].featureValues?.ultracode).toBe(scenario.expected);
      const text = await reply.innerText();
      const args = z.array(z.string()).parse(JSON.parse(text.slice(prefix.length)));
      launches.push(args);
      expect(args[args.indexOf("--effort") + 1]).toBe("xhigh");
      const settingsIndex = args.indexOf("--settings");
      const settings =
        settingsIndex < 0
          ? {}
          : z.record(z.string(), z.unknown()).parse(JSON.parse(args[settingsIndex + 1]));
      expect(settings.ultracode).toBe(scenario.expected);
      await page.screenshot({
        path: testInfo.outputPath(`native-${scenario.name.replaceAll(" ", "-")}.png`),
      });
    }
  } catch (error) {
    await testInfo.attach("before-cleanup", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await writeFile(
      testInfo.outputPath("native-evidence.json"),
      JSON.stringify({ creates, launches }, null, 2),
    );
    await testInfo.attach("native-launch-evidence", {
      body: JSON.stringify({ creates, launches }, null, 2),
      contentType: "application/json",
    });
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
      featureValues: { fast_mode: true },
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
      if (message?.type === "agent.create.request") creates.push(message.config);
      if (
        holdHaiku &&
        message?.type === "provider.features.list.request" &&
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
    expect(creates[0].featureValues).toBeUndefined();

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
    expect(creates[1].featureValues).toEqual({ fast_mode: false });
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
