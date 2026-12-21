import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, test as base, type Page } from "../support/fixtures";
import { startOpenCodeControlPeer } from "../support/helpers/opencode-control-peer";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { gotoWorkspace, clickNewChat } from "../support/helpers/launcher";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

const test = base.extend<{}, { nativePeers: { url: string; home: string } }>({
  nativePeers: [
    async ({ e2eForkProviders }, provide) => {
      expect(e2eForkProviders).toEqual([]);
      const peer = await startOpenCodeControlPeer();
      const home = await mkdtemp(path.join(tmpdir(), "byspace-native-controls-"));
      try {
        await provide({ url: peer.url, home });
      } finally {
        await peer.close();
        await rm(home, { recursive: true, force: true });
      }
    },
    { scope: "worker" },
  ],
  e2eDaemonConfig: [
    async ({ nativePeers }, provide) => {
      const command = [process.execPath, path.resolve("e2e/fixtures/native-controls.mjs")];
      await provide({
        version: 1,
        agents: {
          providers: {
            claude: {
              enabled: true,
              command: [...command, "claude"],
              env: { CLAUDE_CONFIG_DIR: nativePeers.home },
            },
            codex: {
              enabled: true,
              command: [...command, "codex"],
              env: { CODEX_HOME: nativePeers.home },
            },
            pi: {
              enabled: true,
              command: [...command, "pi"],
              env: { PI_CODING_AGENT_DIR: nativePeers.home },
            },
            opencode: { enabled: true, command: [nativePeers.url] },
          },
        },
      });
    },
    { scope: "worker" },
  ],
  e2eDaemonEnvironment: [
    async ({ nativePeers }, provide) => {
      await provide({
        HOME: nativePeers.home,
        USERPROFILE: nativePeers.home,
        CLAUDE_CONFIG_DIR: nativePeers.home,
        CODEX_HOME: nativePeers.home,
        PI_CODING_AGENT_DIR: nativePeers.home,
        OPENCODE_SERVER_URL: nativePeers.url,
        OPENCODE_SERVER_PASSWORD: "",
      });
    },
    { scope: "worker" },
  ],
});

test.use({ actionTimeout: 15_000 });

async function selectModel(page: Page, provider: string, model: string, draft = false) {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  if (draft) await page.getByTestId(`model-provider-${provider}`).click();
  await page.getByTestId(`model-row-${provider}-${model}`).click();
}

async function sendPrompt(page: Page, prompt: string, reply: string) {
  const composer = page
    .getByRole("textbox", { name: "Message agent...", exact: true })
    .filter({ visible: true });
  await composer.fill(prompt);
  await composer.press("Enter");
  await expect(page.getByText(reply, { exact: true })).toBeVisible({ timeout: 30_000 });
}

const cases = [
  {
    provider: "claude",
    first: "claude-sonnet-5-5",
    second: "claude-opus-5-5",
    firstReply: "Native claude: model=claude-sonnet-5-5; mode=default; turn=1",
    secondReply: "Native claude: model=claude-opus-5-5; mode=plan; turn=2",
    restoredReply: "Native claude: model=claude-opus-5-5; mode=plan; turn=3",
  },
  {
    provider: "codex",
    first: "native-a",
    second: "native-b",
    firstReply: "Native codex: model=native-a; effort=low; turn=1",
    secondReply: "Native codex: model=native-b; effort=low; turn=2",
    restoredReply: "Native codex: model=native-b; effort=low; turn=3",
  },
  {
    provider: "pi",
    first: "owned/native-a",
    second: "owned/native-b",
    firstReply: "Native pi: model=native-a; thinking=medium; turn=1",
    secondReply: "Native pi: model=native-b; thinking=medium; turn=2",
    restoredReply: "Native pi: model=native-b; thinking=medium; turn=3",
  },
  {
    provider: "opencode",
    first: "owned/native-a",
    second: "owned/native-b",
    firstReply: "Native opencode: model=native-a; agent=build; variant=default; turn=1",
    secondReply: "Native opencode: model=native-b; agent=build; variant=default; turn=2",
    restoredReply: "Native opencode: model=native-b; agent=build; variant=default; turn=3",
  },
];

for (const scenario of cases) {
  test(`${scenario.provider} native selection, launch, live control and browser recovery`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    const workspace = await seedWorkspace({ repoPrefix: `native-${scenario.provider}-` });
    try {
      await gotoWorkspace(page, workspace.workspaceId);
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await selectModel(page, scenario.provider, scenario.first, true);
      await page.screenshot({ path: testInfo.outputPath("draft-selection.png") });
      await submitDraftAgent(page, "Verify native launch");
      await expect(page.getByText(scenario.firstReply, { exact: true })).toBeVisible({
        timeout: 30_000,
      });
      await selectModel(page, scenario.provider, scenario.second);
      if (scenario.provider === "claude") {
        await page.getByTestId("mode-control").filter({ visible: true }).click();
        await page.getByRole("option", { name: /^Plan/ }).click();
        await expect(page.getByRole("button", { name: /^Select agent mode \(Plan/ })).toBeVisible();
        await page.getByTestId("mode-control").filter({ visible: true }).click();
        await page.getByRole("option", { name: /^Auto mode/ }).click();
        await expect(
          page.getByText(
            "Auto mode is disabled by the controlled peer; select Plan or Always ask.",
            { exact: true },
          ),
        ).toBeVisible();
        await expect(page.getByRole("button", { name: /^Select agent mode \(Plan/ })).toBeVisible();
        await page.screenshot({ path: testInfo.outputPath("rejected-mode.png") });
      }
      await sendPrompt(page, "Verify live native control", scenario.secondReply);
      await page.screenshot({ path: testInfo.outputPath("live-control.png") });
      await page.reload();
      await expect(page.getByText(scenario.firstReply, { exact: true })).toBeVisible({
        timeout: 30_000,
      });
      await expect(page.getByText(scenario.secondReply, { exact: true })).toBeVisible();
      await sendPrompt(page, "Verify browser recovery", scenario.restoredReply);
      await page.screenshot({ path: testInfo.outputPath("recovered-timeline.png") });
    } catch (error) {
      await writeFile(
        testInfo.outputPath("failure-ui.txt"),
        await page.locator("body").ariaSnapshot(),
      );
      await testInfo.attach("failure-ui", {
        path: testInfo.outputPath("failure-ui.txt"),
        contentType: "text/plain",
      });
      throw error;
    } finally {
      await workspace.cleanup();
    }
  });
}
