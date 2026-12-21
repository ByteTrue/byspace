import { expect } from "../support/fixtures";
import {
  addProvider,
  dedicatedTest as test,
  providerLabels,
} from "../support/helpers/dedicated-provider-controls";
import { bindDedicatedProvider } from "../support/helpers/dedicated-provider-command";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { openSettingsHost, openSettingsHostSection } from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import {
  applyProfileFromPicker,
  createAgentProfileFromEmptyState,
  expectAgentProfile,
  openAgentProfileSettings,
} from "../support/helpers/agent-profiles";
import { waitForDraftComposer } from "../support/helpers/command-center-agent-controls";

test.describe.configure({ timeout: 180_000 });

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

test.use({ e2eWorkerIsolation: "optional-provider-catalog" });

for (const provider of ["omp", "muse"] as const) {
  test.describe(`${provider} optional catalog`, () => {
    test(`${provider} is opt-in, discovers native catalog and supplies profile defaults`, async ({
      page,
    }, testInfo) => {
      await gotoAppShell(page);
      await openSettings(page);
      await openSettingsHost(page, getServerId());
      await openSettingsHostSection(page, getServerId(), "providers");
      const providers = page.getByTestId("provider-list");
      await expect(providers.locator('[data-testid^="provider-row-"]')).toHaveCount(5);
      for (const id of ["claude", "codex", "opencode", "pi", "mock"]) {
        await expect(page.getByTestId(`provider-row-${id}`)).toBeVisible();
      }
      for (const id of ["omp", "muse", "copilot"]) {
        await expect(page.getByTestId(`provider-row-${id}`)).toHaveCount(0);
      }
      await page.screenshot({ path: testInfo.outputPath("four-defaults-disabled.png") });
      await addProvider(page, provider);
      await expect(page.getByTestId("provider-discovered-models")).toContainText("Native fixture");
      await page.screenshot({ path: testInfo.outputPath(`${provider}-native-settings.png`) });
      await openAgentProfileSettings(page);
      const name = `${provider} native profile`;
      await createAgentProfileFromEmptyState(page, {
        name,
        provider: providerLabels[provider],
        model: "Native fixture",
      });
      await expectAgentProfile(page, { name, tags: ["Native fixture"] });
      const workspace = await seedWorkspace({ repoPrefix: `${provider}-opt-in-` });
      try {
        await gotoWorkspace(page, workspace.workspaceId);
        await clickNewChat(page);
        await waitForDraftComposer(page);
        await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
        await applyProfileFromPicker(page, name);
        await expect(
          page.getByTestId("combined-model-selector").filter({ visible: true }),
        ).toContainText("Native fixture");
        await page.screenshot({ path: testInfo.outputPath(`${provider}-profile-draft.png`) });
      } finally {
        await workspace.cleanup();
      }
    });
  });
}

test.describe("Derived provider catalog", () => {
  test("derived OMP keeps native catalog, Settings identity and Agent profile selection", async ({
    page,
  }, testInfo) => {
    const native = bindDedicatedProvider({
      provider: "omp",
      preset: { extends: "omp", label: "Oh My Pi", command: ["omp", "--mode", "rpc-ui"] },
    });
    const derived = { ...native, label: "Derived OMP", enabled: true };
    const connection = await connectToDaemon<DaemonConnection>({
      connectionIdPrefix: "derived-omp",
    });
    try {
      await connection.patchDaemonConfig({
        providers: {
          "derived-omp": derived,
        },
      });
      expect((await connection.getDaemonConfig()).config.providers?.["derived-omp"]).toEqual(
        derived,
      );
    } finally {
      await connection.close();
    }
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    await page.getByTestId("provider-row-derived-omp").click();
    await page.getByTestId("provider-refresh").first().click();
    await expect(page.getByTestId("provider-discovered-models")).toContainText("Native fixture", {
      timeout: 30_000,
    });
    await page.screenshot({ path: testInfo.outputPath("derived-settings.png") });
    await openAgentProfileSettings(page);
    await page
      .getByTestId("agent-profiles-card")
      .getByRole("button", { name: "New profile", exact: true })
      .click();
    await page.getByRole("textbox", { name: "Name", exact: true }).fill("Derived native");
    await page.getByTestId("agent-profile-model-trigger").click();
    await page.getByPlaceholder("Search models...").fill("Native fixture");
    await page.getByTestId("model-row-derived-omp-fixture/native").click();
    await page.getByTestId("agent-profile-save-button").click();
    await expectAgentProfile(page, { name: "Derived native", tags: ["Native fixture"] });
    const workspace = await seedWorkspace({ repoPrefix: "derived-native-" });
    try {
      await gotoWorkspace(page, workspace.workspaceId);
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
      await applyProfileFromPicker(page, "Derived native");
      await expect(
        page.getByTestId("combined-model-selector").filter({ visible: true }),
      ).toContainText("Native fixture");
      await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
      await page.getByTestId("model-provider-derived-omp").click();
      await expect(page.getByTestId("model-row-derived-omp-fixture/native")).toHaveAttribute(
        "aria-selected",
        "true",
      );
      await page.screenshot({ path: testInfo.outputPath("derived-profile-draft.png") });
    } finally {
      await workspace.cleanup();
    }
  });
});
