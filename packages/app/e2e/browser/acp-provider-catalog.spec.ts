import {
  closeModelPicker,
  openModelPicker,
  seedAgentProfiles,
} from "../support/helpers/agent-profiles";
import { expectComposerVisible } from "../support/helpers/composer";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-client";
import { writeFile } from "node:fs/promises";
import { expect, test } from "../support/fixtures";
import { chooseProviderAction } from "../support/helpers/provider-header";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { connectDaemonClient } from "../support/helpers/daemon-client-loader";
import { getServerId } from "../support/helpers/server-id";
import {
  expectProviderInstalledInSettings,
  findAcpCatalogProvider,
  installAcpCatalogProvider,
  openProviderRegistry,
  openProviderDetail,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";

const ACP_PROVIDER = {
  id: "minimax-code",
  name: "MiniMax Code",
};

interface ProviderCatalogDaemonClient {
  getLastServerInfoMessage(): {
    features?: {
      gooseProvider?: boolean;
      fxProvider?: boolean;
      hopliteProvider?: boolean;
      plugins?: boolean;
    };
  } | null;
  connect(): Promise<void>;
  close(): Promise<void>;
  getDaemonConfig(): Promise<{ config: { providers?: Record<string, unknown> } }>;
  getProvidersSnapshot(): Promise<{ entries: Array<{ provider: string }> }>;
  patchDaemonConfig(config: {
    removeProviders?: string[];
    providers?: Record<
      string,
      { enabled: boolean; command: string[]; env: Record<string, string> }
    >;
  }): Promise<unknown>;
}

test.describe("ACP provider catalog", () => {
  test("adds MiniMax Code from settings", async ({ page }) => {
    const client = await connectDaemonClient<ProviderCatalogDaemonClient>({
      clientIdPrefix: "provider-catalog-e2e",
    });
    try {
      await gotoAppShell(page);
      await openSettings(page);
      await openSettingsHost(page, getServerId());
      await openSettingsHostSection(page, getServerId(), "providers");
      await openProviderRegistry(page, "header");

      await installAcpCatalogProvider(page, ACP_PROVIDER.name);
      await expectProviderInstalledInSettings(page, ACP_PROVIDER.name);
    } finally {
      await client.patchDaemonConfig({ removeProviders: [ACP_PROVIDER.id] }).catch(() => undefined);
      await client.close().catch(() => undefined);
    }
  });
});

test("adds fx from the catalog with only a config entry", async ({ page }, testInfo) => {
  const client = await connectDaemonClient<ProviderCatalogDaemonClient>({
    clientIdPrefix: "fx-catalog-e2e",
  });
  try {
    expect(client.getLastServerInfoMessage()?.features?.fxProvider).toBe(true);
    await client.patchDaemonConfig({ removeProviders: ["fx"] });
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    await openProviderRegistry(page, "header");

    await findAcpCatalogProvider(page, "fx");
    await page.screenshot({ path: testInfo.outputPath("fx-catalog.png") });
    await installAcpCatalogProvider(page, "fx");
    await expectProviderInstalledInSettings(page, "fx");
    await page.screenshot({ path: testInfo.outputPath("fx-installed.png") });
    expect((await client.getDaemonConfig()).config.providers?.fx).toEqual({ enabled: true });
  } finally {
    await client.patchDaemonConfig({ removeProviders: ["fx"] }).catch(() => undefined);
    await client.close().catch(() => undefined);
  }
});

test("adds Hoplite from the catalog", async ({ page }, testInfo) => {
  const client = await connectDaemonClient<ProviderCatalogDaemonClient>({
    clientIdPrefix: "hoplite-catalog-e2e",
  });
  try {
    expect(client.getLastServerInfoMessage()?.features?.hopliteProvider).toBe(true);
    await client.patchDaemonConfig({ removeProviders: ["hoplite"] });
    expect(
      (await client.getProvidersSnapshot()).entries.some((entry) => entry.provider === "hoplite"),
    ).toBe(false);
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    await expect(
      page.getByRole("button", { name: "Hoplite provider details", exact: true }),
    ).toHaveCount(0);
    await openProviderRegistry(page, "header");
    await findAcpCatalogProvider(page, "Hoplite");
    await page.screenshot({ path: testInfo.outputPath("hoplite-catalog.png") });
    await installAcpCatalogProvider(page, "Hoplite");
    await expectProviderInstalledInSettings(page, "Hoplite");
    await page.screenshot({ path: testInfo.outputPath("hoplite-installed.png") });
    expect((await client.getDaemonConfig()).config.providers?.hoplite).toEqual({ enabled: true });
    await writeFile(
      testInfo.outputPath("hoplite-added.json"),
      JSON.stringify(await client.getProvidersSnapshot(), null, 2),
    );
    await removeHoplite(page);
    await expect(
      page.getByRole("button", { name: "Hoplite provider details", exact: true }),
    ).toHaveCount(0);
    // The row leaves the list once Remove is confirmed, before the daemon answers.
    await expect
      .poll(async () => (await client.getDaemonConfig()).config.providers?.hoplite)
      .toBeUndefined();
    await expect
      .poll(async () =>
        (await client.getProvidersSnapshot()).entries.some((entry) => entry.provider === "hoplite"),
      )
      .toBe(false);
    await writeFile(
      testInfo.outputPath("hoplite-removed.json"),
      JSON.stringify(await client.getProvidersSnapshot(), null, 2),
    );
    await openProviderRegistry(page, "header");
    await findAcpCatalogProvider(page, "Hoplite");
    await page.screenshot({ path: testInfo.outputPath("hoplite-removed.png") });
    await installAcpCatalogProvider(page, "Hoplite");
    await expectProviderInstalledInSettings(page, "Hoplite");
  } finally {
    await client.patchDaemonConfig({ removeProviders: ["hoplite"] }).catch(() => undefined);
    await client.close().catch(() => undefined);
  }
});

async function removeHoplite(page: import("@playwright/test").Page): Promise<void> {
  await openProviderDetail(page, "Hoplite");
  page.once("dialog", (dialog) => {
    void dialog.accept();
  });
  await chooseProviderAction(page, "Remove");
}

test("model selector excludes Hoplite before opt-in", async ({ page }, testInfo) => {
  const client = await connectDaemonClient<ProviderCatalogDaemonClient>({
    clientIdPrefix: "hoplite-picker",
  });
  const profiles = await seedAgentProfiles([
    { id: "hoplite-picker-anchor", name: "Picker anchor", provider: "mock" },
  ]);
  const workspace = await seedWorkspace({ repoPrefix: "hoplite-picker-" });
  try {
    await client.patchDaemonConfig({ removeProviders: ["hoplite"] });
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await expectComposerVisible(page);
    await openModelPicker(page);
    await expect(page.getByTestId("model-provider-mock")).toBeVisible();
    await expect(page.getByTestId("model-provider-hoplite")).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("hoplite-model-selector-absent.png") });
    await closeModelPicker(page);
  } finally {
    await workspace.cleanup();
    await profiles.restore();
    await client.close();
  }
});

test("adds bundled goose from the catalog", async ({ page }) => {
  const client = await connectDaemonClient<ProviderCatalogDaemonClient>({
    clientIdPrefix: "goose-catalog-e2e",
  });
  try {
    expect(client.getLastServerInfoMessage()?.features?.gooseProvider).toBe(true);
    await client.patchDaemonConfig({ removeProviders: ["goose"] });
    await gotoAppShell(page);
    await addGooseFromSettings(page, getServerId());
    expect((await client.getDaemonConfig()).config.providers?.goose).toEqual({ enabled: true });
  } finally {
    await client.patchDaemonConfig({ removeProviders: ["goose"] });
    await client.close();
  }
});

async function addGooseFromSettings(page: import("@playwright/test").Page, serverId: string) {
  await openSettings(page);
  await openSettingsHost(page, serverId);
  await openSettingsHostSection(page, serverId, "providers");
  await openProviderRegistry(page, "header");
  await installAcpCatalogProvider(page, "goose");
  await expectProviderInstalledInSettings(page, "goose");
}
