import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { z } from "zod";
import { expect, test } from "../support/fixtures";
import { openModelPicker } from "../support/helpers/agent-profiles";
import { expectComposerVisible } from "../support/helpers/composer";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { openAgentRoute } from "../support/helpers/mock-agent";
import { seedWorkspace } from "../support/helpers/seed-connection";

const PROVIDER = "refresh-catalog";
const LABEL = "Refresh Catalog";
const catalogConfigSchema = z
  .object({
    agents: z
      .object({
        providers: z
          .object({
            [PROVIDER]: z.object({ models: z.array(z.unknown()) }).passthrough(),
          })
          .passthrough(),
      })
      .passthrough(),
  })
  .passthrough();

function models(count: number) {
  return Array.from({ length: count }, (_, index) => ({
    id: `refresh-${index}`,
    label: `Refresh model ${index}`,
    description: "Catalog refresh regression",
  }));
}

test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        [PROVIDER]: {
          extends: "pi",
          label: LABEL,
          enabled: true,
          command: [process.execPath, path.resolve("e2e/fixtures/fake-pi-rpc.mjs")],
          models: models(17),
        },
      },
    },
  },
});

async function writeCatalogModels(count: number): Promise<void> {
  const home = process.env.E2E_BYSPACE_HOME;
  if (!home) throw new Error("E2E_BYSPACE_HOME is not set");
  const configPath = path.join(home, "config.json");
  const rawConfig = await readFile(configPath, "utf8");
  const config = catalogConfigSchema.parse(JSON.parse(rawConfig));
  config.agents.providers[PROVIDER].models = models(count);
  // Change only the catalog source. Going through patchDaemonConfig would invalidate every scope
  // before the Refresh button under test is clicked and would not reproduce the stale-cache bug.
  await writeFile(configPath, `${JSON.stringify(config, null, 2)}\n`);
}

test("settings Refresh updates the workspace picker and its persisted catalog", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const session = await seedWorkspace({ repoPrefix: "provider-model-refresh-" });
  const agent = await session.connection.createAgent({
    provider: PROVIDER,
    cwd: session.repoPath,
    workspaceId: session.workspaceId,
    title: "Provider model refresh e2e",
    model: "refresh-0",
  });
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "provider-model-refresh",
  });

  try {
    // Seed the old project-scoped catalog that a previously used session would already have.
    await connection.refreshProvidersSnapshot({ cwd: session.repoPath, providers: [PROVIDER] });
    await openAgentRoute(page, { workspaceId: session.workspaceId, agentId: agent.id });
    await expectComposerVisible(page);
    await openModelPicker(page);
    const picker = page.getByTestId("combobox-desktop-container").filter({ visible: true });
    await picker.getByPlaceholder("Search models...").fill("Refresh model 20");
    await expect(picker.getByTestId(`model-row-${PROVIDER}-refresh-20`)).toHaveCount(0);
    // Search results replace the provider chrome, including its settings action.
    await picker.getByPlaceholder("Search models...").fill("");
    await page.getByTestId(`selector-header-settings-${PROVIDER}`).click();

    const settings = page.getByTestId("provider-detail-sheet");
    await expect(settings).toBeVisible();
    const catalogStatus = settings.getByText(/^\d+ · Checked/);
    await expect(catalogStatus).toContainText("17");

    await writeCatalogModels(21);
    // Discovery can outlast the UI assertion while the sheet still shows the previous count.
    // Observe the targeted host push, not a workspace update or the initial full catalog.
    const refreshed = new Promise<void>((resolve) => {
      const unsubscribe = connection.on("providers_snapshot_update", ({ payload }) => {
        if (
          payload.cwd ||
          payload.entries.length !== 1 ||
          payload.entries[0]?.provider !== PROVIDER
        ) {
          return;
        }
        unsubscribe();
        resolve();
      });
    });
    await settings.getByRole("button", { name: "Refresh", exact: true }).click();
    await refreshed;
    await expect(catalogStatus).toContainText("21");

    await settings.getByRole("button", { name: "Close", exact: true }).click();
    await expect(settings).not.toBeVisible();
    await picker.getByPlaceholder("Search models...").fill("Refresh model 20");
    await expect(picker.getByTestId(`model-row-${PROVIDER}-refresh-20`)).toBeVisible();

    await page.reload();
    await expectComposerVisible(page);
    await openModelPicker(page);
    const reloadedPicker = page.getByTestId("combobox-desktop-container").filter({ visible: true });
    await reloadedPicker.getByPlaceholder("Search models...").fill("Refresh model 20");
    await expect(reloadedPicker.getByTestId(`model-row-${PROVIDER}-refresh-20`)).toBeVisible();
  } finally {
    await connection.close();
    await session.cleanup();
  }
});
