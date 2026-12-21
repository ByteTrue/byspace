import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test } from "../support/fixtures";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import {
  closeModelPicker,
  expectModelSearchEmptyState,
  expectModelPickerHeight,
  expectModelPickerWidth,
  expectModelSearchResult,
  expectPinnedProfilesHidden,
  openModelPicker,
  readModelPickerHeight,
  readModelPickerWidth,
  searchAllModels,
  seedAgentProfiles,
  seedModelProvider,
  expectSearchResultsVirtualized,
} from "../support/helpers/agent-profiles";
import { expectComposerVisible } from "../support/helpers/composer";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";

const MOCK_PROVIDER_LABEL = "Mock Load Test";

// Its fast model deliberately carries the same label as the mock provider's, so
// the only thing telling the two result rows apart is the provider name.
const STUDIO = {
  id: "mock-studio",
  label: "Mock Studio",
  models: [
    { id: "studio-fast", label: "Ten second stream", description: "Studio quick pass" },
    { id: "studio-deep", label: "Studio deep think", description: "Studio long pass" },
  ],
};

// A pinned profile also proves that host-wide search replaces profile shortcuts.
const PINNED_SEARCH_PROFILE = {
  id: "agent_profile_e2e_search_root",
  name: "Search anchor",
  provider: "mock",
};

const LARGE_CATALOG_SIZE = 200;
const LARGE_CATALOG = {
  id: "mock-bulk",
  label: "Mock Bulk",
  models: Array.from({ length: LARGE_CATALOG_SIZE }, (_, index) => ({
    id: `bulk-${index}`,
    label: `Bulk model ${index}`,
    description: `Bulk search result ${index}`,
  })),
};

async function expectProviderCatalog(provider: typeof STUDIO): Promise<void> {
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "model-search-catalog",
  });
  try {
    await expect
      .poll(async () => {
        const snapshot = await connection.getProvidersSnapshot();
        return snapshot.entries.find((entry) => entry.provider === provider.id);
      })
      .toMatchObject({
        provider: provider.id,
        label: provider.label,
        enabled: true,
        status: "ready",
        models: provider.models.map((model) => ({
          ...model,
          provider: provider.id,
          isSelectable: true,
        })),
      });
  } finally {
    try {
      const snapshot = await connection.getProvidersSnapshot();
      await test.info().attach(`provider-catalog-${provider.id}`, {
        body: JSON.stringify(snapshot, null, 2),
        contentType: "application/json",
      });
    } finally {
      await connection.close();
    }
  }
}

test.describe("Cross-provider model search", () => {
  test("one query over the picker reaches every provider and names each result's provider", async ({
    page,
  }) => {
    const provider = await seedModelProvider(STUDIO);
    const profile = await seedAgentProfiles([PINNED_SEARCH_PROFILE]);
    const workspace = await seedWorkspace({ repoPrefix: "model-search-providers-" });

    try {
      await expectProviderCatalog(STUDIO);
      await test.step("open a draft composer that can reach every provider", async () => {
        await gotoWorkspace(page, workspace.workspaceId);
        await clickNewChat(page);
        await expectComposerVisible(page);
        await openModelPicker(page);
        // The pane count decides the frame, so a provider that is still loading would move the
        // width between this read and the search.
        await expect(page.getByTestId(`model-provider-${STUDIO.id}`)).toBeVisible();
      });
      const restingWidth = await readModelPickerWidth(page);

      await test.step("one query returns the same model label from two providers", async () => {
        await searchAllModels(page, "ten second stream");
        await expectModelSearchResult(page, {
          provider: "mock",
          modelId: "ten-second-stream",
          modelLabel: "Ten second stream",
          providerLabel: MOCK_PROVIDER_LABEL,
        });
        await expectModelSearchResult(page, {
          provider: STUDIO.id,
          modelId: "studio-fast",
          modelLabel: "Ten second stream",
          providerLabel: STUDIO.label,
        });
        await expectModelPickerWidth(page, restingWidth);
      });

      await test.step("searching by provider name reaches that provider's own models", async () => {
        await searchAllModels(page, "studio deep");
        await expectModelSearchResult(page, {
          provider: STUDIO.id,
          modelId: "studio-deep",
          modelLabel: "Studio deep think",
          providerLabel: STUDIO.label,
        });
      });

      await test.step("results replace the pinned profiles", async () => {
        await expectPinnedProfilesHidden(page);
      });

      // Search falls back to subsequence matching, so "no matches" needs letters
      // that cannot be picked out of a model label or description in order.
      await test.step("a query with no matches repeats the query back", async () => {
        await searchAllModels(page, "zzz");
        await expectModelSearchEmptyState(page, "zzz");
        await closeModelPicker(page);
      });
    } finally {
      await workspace.cleanup();
      await profile.restore();
      await provider.restore();
    }
  });

  test("desktop search keeps its frame stable and virtualizes a host-wide catalog", async ({
    page,
  }) => {
    const provider = await seedModelProvider(LARGE_CATALOG);
    const profile = await seedAgentProfiles([PINNED_SEARCH_PROFILE]);
    const workspace = await seedWorkspace({ repoPrefix: "model-search-large-catalog-" });

    try {
      await expectProviderCatalog(LARGE_CATALOG);
      await test.step("open the host-wide model picker", async () => {
        await gotoWorkspace(page, workspace.workspaceId);
        await clickNewChat(page);
        await expectComposerVisible(page);
        await openModelPicker(page);
        // Wait for the large provider to finish loading and render its pane.
        // This also proves the two-pane frame has settled before measuring it.
        await page.getByTestId(`model-provider-${LARGE_CATALOG.id}`).click();
        await expect(page.getByTestId(`model-row-${LARGE_CATALOG.id}-bulk-0`)).toBeVisible();
      });

      const restingHeight = await readModelPickerHeight(page);
      const restingWidth = await readModelPickerWidth(page);

      await test.step("a broad query renders only the visible result window", async () => {
        await searchAllModels(page, "bulk model");
        await expectSearchResultsVirtualized(page, {
          provider: LARGE_CATALOG.id,
          total: LARGE_CATALOG_SIZE,
        });
        await expectModelPickerHeight(page, restingHeight);
        await expectModelPickerWidth(page, restingWidth);
      });

      await test.step("keyboard navigation reveals rows beyond the mounted window", async () => {
        // Search initially highlights Bulk model 0, so 25 ArrowDowns reach a
        // row that starts beyond the visible window and its overscan.
        for (let index = 0; index < 25; index += 1) {
          await page.keyboard.press("ArrowDown");
        }
        const activeRow = page.locator('[data-model-browser-row="true"][data-active="true"]');
        await expect(activeRow).toBeVisible();
        await expect(activeRow).toHaveAttribute(
          "data-testid",
          new RegExp(`^model-row-${LARGE_CATALOG.id}-`),
        );
        await expectSearchResultsVirtualized(page, {
          provider: LARGE_CATALOG.id,
          total: LARGE_CATALOG_SIZE,
        });
      });

      await test.step("narrowing to one result does not resize the picker", async () => {
        await searchAllModels(page, "bulk model 199");
        await expectModelSearchResult(page, {
          provider: LARGE_CATALOG.id,
          modelId: "bulk-199",
          modelLabel: "Bulk model 199",
          providerLabel: LARGE_CATALOG.label,
        });
        await expectModelPickerHeight(page, restingHeight);
        await expectModelPickerWidth(page, restingWidth);
      });
    } finally {
      await workspace.cleanup();
      await profile.restore();
      await provider.restore();
    }
  });
});
