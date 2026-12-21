import path from "node:path";
import { execFile } from "node:child_process";
import { mkdir } from "node:fs/promises";
import { promisify } from "node:util";
import { expect, test } from "../support/fixtures";
import {
  editAgentProfile,
  applyProfileFromPicker,
  openAgentProfileSettings,
  openModelPicker,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  expectWorkspaceAgentConfiguration,
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

const binaryDirectory = path.resolve("../.dev/bin");
const configDirectory = path.resolve("../.dev/fixtures/scoped-mode-claude");
await mkdir(binaryDirectory, { recursive: true });
await mkdir(configDirectory, { recursive: true });
const fixtureBinary = path.join(
  binaryDirectory,
  process.platform === "win32" ? "scoped-mode-claude.exe" : "scoped-mode-claude",
);
await promisify(execFile)(
  "go",
  ["build", "-p", "1", "-o", fixtureBinary, "./e2e/fixtures/scoped-mode-claude"],
  { env: { ...process.env, GOMAXPROCS: "2" } },
);

test.use({
  e2eDaemonEnvironment: { CLAUDE_CONFIG_DIR: configDirectory },
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        "scoped-claude": {
          extends: "claude",
          label: "Scoped Claude",
          enabled: true,
          command: [fixtureBinary],
          env: { CLAUDE_CONFIG_DIR: configDirectory },
        },
      },
    },
  },
});

test("derived native modes survive profile save, creation, and browser reload", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  const profiles = await seedAgentProfiles([
    {
      id: "scoped-plan",
      name: "Scoped plan",
      provider: "scoped-claude",
      model: "claude-opus-4-6",
      modeId: "default",
    },
  ]);
  const workspace = await seedWorkspace({ repoPrefix: "scoped-native-modes-" });
  try {
    await openAgentProfileSettings(page);
    await editAgentProfile(page, "Scoped plan", { mode: "Plan mode" });
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await openModelPicker(page);
    await applyProfileFromPicker(page, "Scoped plan");
    await expect(page.getByTestId("mode-control").filter({ visible: true })).toContainText(
      "Plan mode",
    );
    await submitDraftAgent(page, "Verify the derived native mode");
    await expect(page.getByText("Native mode plan", { exact: true }).first()).toBeVisible();
    await expectWorkspaceAgentConfiguration(workspace, {
      provider: "scoped-claude",
      model: "claude-opus-4-6",
      modeId: "plan",
    });
    await page.screenshot({ path: testInfo.outputPath("derived-created.png") });
    await page.reload();
    await expect(page.getByText("Native mode plan", { exact: true }).first()).toBeVisible();
    const modeControl = page.getByTestId("mode-control").filter({ visible: true });
    await expect(modeControl).toContainText("Plan mode");
    await modeControl.click();
    await expect(page.getByRole("option", { name: "Bypass", exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("derived-restored-modes.png") });
    await page.keyboard.press("Escape");
  } finally {
    await workspace.cleanup();
    await profiles.restore();
  }
});
