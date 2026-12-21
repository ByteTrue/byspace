import { statSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { SessionOutboundMessage } from "@/protocol/messages";
import { z } from "zod";
import { expect, test } from "../support/fixtures";
import { openModelPicker } from "../support/helpers/agent-profiles";
import { expectComposerVisible } from "../support/helpers/composer";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";

const PROVIDER = "refresh-catalog";
const UNRELATED = "preserved-catalog";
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

// Verify the only runnable provider before the worker persists its configuration.
const fixtureCommand = [process.execPath, path.resolve("e2e/fixtures/fake-pi-rpc.mjs")];
for (const file of fixtureCommand) {
  if (!file.trim() || !path.isAbsolute(file) || !statSync(file).isFile()) {
    throw new Error(`Invalid provider fixture file: ${file}`);
  }
}

test.use({
  e2eDaemonConfig: {
    version: 1,
    daemon: {
      update: { autoCheck: false, autoDownload: false, idleAutoRestart: false },
      relay: { enabled: false },
      tunnel: { enabled: false },
    },
    agents: {
      providers: {
        [PROVIDER]: {
          extends: "pi",
          label: LABEL,
          enabled: true,
          command: fixtureCommand,
          models: models(17),
        },
        [UNRELATED]: {
          extends: "pi",
          label: "Preserved Catalog",
          enabled: true,
          command: fixtureCommand,
          models: [{ id: "preserved", label: "Preserved model" }],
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
  // Change only the catalog source. Patching configuration would invalidate every scope first.
  await writeFile(configPath, `${JSON.stringify(config, null, 2)}\n`);
}

test("settings Refresh preserves the complete workspace catalog through persistence and compact layout", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const session = await seedWorkspace({ repoPrefix: "provider-model-refresh-" });
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "provider-model-refresh",
  });
  type Snapshot = Extract<SessionOutboundMessage, { type: "providers_snapshot_update" }>["payload"];
  const updates: Snapshot[] = [];
  const unsubscribe = connection.on("providers_snapshot_update", ({ payload }) =>
    updates.push(payload),
  );
  const preservesUnrelated = (snapshot: Snapshot) =>
    snapshot.entries.some(
      (entry) =>
        entry.provider === UNRELATED &&
        entry.status === "ready" &&
        entry.models?.some((model) => model.id === "preserved"),
    );
  const hasRefreshedTarget = (snapshot: Snapshot) =>
    snapshot.entries.some(
      (entry) =>
        entry.provider === PROVIDER &&
        entry.status === "ready" &&
        entry.models?.length === 21 &&
        entry.models.some((model) => model.id === "refresh-20"),
    );

  try {
    await connection.refreshProvidersSnapshot({
      cwd: session.repoPath,
      providers: [PROVIDER, UNRELATED],
    });
    // Existing agents intentionally restrict their picker to their own provider. A workspace
    // draft is the consumer that must preserve and search the entire scoped provider catalog.
    await gotoWorkspace(page, session.workspaceId);
    await clickNewChat(page);
    await expectComposerVisible(page);
    await openModelPicker(page);
    const picker = page.getByTestId("combobox-desktop-container").filter({ visible: true });
    const search = picker.getByPlaceholder("Search models...");
    await search.fill("Preserved model");
    await expect(picker.getByTestId(`model-row-${UNRELATED}-preserved`)).toBeVisible();
    await search.fill("Refresh model 20");
    await expect(picker.getByTestId(`model-row-${PROVIDER}-refresh-20`)).toHaveCount(0);
    await search.fill("");
    await picker.getByTestId(`model-provider-${PROVIDER}`).click();
    await page.getByTestId(`selector-header-settings-${PROVIDER}`).click();

    const settings = page.getByTestId("provider-detail-sheet");
    await expect(settings).toBeVisible();
    const catalogStatus = settings.getByText(/^\d+ · Checked/);
    await expect(catalogStatus).toContainText("17");

    await writeCatalogModels(21);
    updates.length = 0;
    await settings.getByRole("button", { name: "Refresh", exact: true }).click();
    // Require the changed target AND the unrelated ready provider, in both scopes.
    // A loading push, a one-entry update, or an unchanged full snapshot cannot satisfy this.
    await expect
      .poll(() =>
        updates.some(
          (snapshot) =>
            !snapshot.cwd && hasRefreshedTarget(snapshot) && preservesUnrelated(snapshot),
        ),
      )
      .toBe(true);
    await expect
      .poll(() =>
        updates.some(
          (snapshot) =>
            snapshot.cwd?.replaceAll("\\", "/") === session.repoPath.replaceAll("\\", "/") &&
            hasRefreshedTarget(snapshot) &&
            preservesUnrelated(snapshot),
        ),
      )
      .toBe(true);
    await expect(catalogStatus).toContainText("21");

    await settings.getByRole("button", { name: "Close", exact: true }).click();
    await expect(settings).not.toBeVisible();
    await search.fill("Refresh model 20");
    await expect(picker.getByTestId(`model-row-${PROVIDER}-refresh-20`)).toBeVisible();
    await search.fill("Preserved model");
    await expect(picker.getByTestId(`model-row-${UNRELATED}-preserved`)).toBeVisible();

    await page.reload();
    await expectComposerVisible(page);
    await openModelPicker(page);
    const reloadedPicker = page.getByTestId("combobox-desktop-container").filter({ visible: true });
    const reloadedSearch = reloadedPicker.getByPlaceholder("Search models...");
    await reloadedSearch.fill("Refresh model 20");
    await expect(reloadedPicker.getByTestId(`model-row-${PROVIDER}-refresh-20`)).toBeVisible();
    await reloadedSearch.fill("Preserved model");
    await expect(reloadedPicker.getByTestId(`model-row-${UNRELATED}-preserved`)).toBeVisible();

    await page.setViewportSize({ width: 390, height: 844 });
    await page.reload();
    await expectComposerVisible(page);
    await page.getByTestId("combined-model-selector").filter({ visible: true }).first().click();
    await page.getByTestId("agent-controls-model").click();
    const compactSearch = page.getByTestId("model-search-all-input");
    await compactSearch.fill("Refresh model 20");
    await expect(page.getByTestId(`model-row-${PROVIDER}-refresh-20`)).toBeVisible();
    await compactSearch.fill("Preserved model");
    await expect(page.getByTestId(`model-row-${UNRELATED}-preserved`)).toBeVisible();
  } catch (error) {
    // Capture before closing connections/projects: teardown can remove the useful failing UI.
    const screenshotPath = testInfo.outputPath("catalog-before-cleanup.png");
    const updatesPath = testInfo.outputPath("catalog-updates.json");
    await Promise.allSettled([
      page.screenshot({ path: screenshotPath }).then(() =>
        testInfo.attach("catalog-before-cleanup", {
          path: screenshotPath,
          contentType: "image/png",
        }),
      ),
      writeFile(updatesPath, JSON.stringify(updates)).then(() =>
        testInfo.attach("catalog-updates", { path: updatesPath, contentType: "application/json" }),
      ),
    ]);
    throw error;
  } finally {
    unsubscribe();
    await connection.close();
    await session.cleanup();
  }
});
