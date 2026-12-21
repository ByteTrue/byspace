import path from "node:path";
import { expect, test } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { getServerId } from "../support/helpers/server-id";
import {
  openProviderDetail,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";

const helper = path.resolve("e2e/fixtures/provider-account-usage.mjs");
const providers = ["omp", "muse", "antigravity"] as const;

test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: Object.fromEntries(
        providers.map((provider) => [
          provider,
          {
            command: [
              process.execPath,
              helper,
              "--provider",
              provider,
              ...(provider === "antigravity" ? ["acp"] : []),
            ],
            enabled: true,
          },
        ]),
      ),
    },
  },
});

const providersForDisplay = [
  {
    id: "omp",
    title: "Oh My Pi",
    tier: "Fixture Plus",
    rows: [["5 hour", "37%", "2030-01-01T00:00:00Z"]],
  },
  {
    id: "muse",
    title: "Muse Code",
    tier: "Fixture Muse Pro",
    rows: [
      ["Current window", "42%", "2030-01-01T01:00:00Z"],
      ["Weekly", "61%", "2030-01-06T00:00:00Z"],
    ],
  },
] as const;

test("host quota sources distinguish unsupported and missing and refresh only on request", async ({
  page,
}) => {
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  await expect(page.getByTestId("usage-source-claude")).toContainText("Not supported");
  await expect(page.getByTestId("usage-source-codex")).toContainText("No account report");
  const omp = page.getByTestId("usage-source-omp");
  await expect(omp).toContainText("Not refreshed");
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
  await omp.getByRole("button", { name: "Refresh usage", exact: true }).click();
  await expect(omp).toContainText("Fixture Plus");
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
  await omp.getByRole("switch").click();
  await expect(omp.getByText("Fixture Plus", { exact: true })).toHaveCount(0);
  await page.reload();
  await expect(page.getByTestId("usage-source-omp").getByRole("switch")).not.toBeChecked();
});

test("Antigravity quota remains manual-only and renders native grouped limits", async ({
  page,
}) => {
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  const agy = page.getByTestId("usage-source-antigravity");
  await expect(agy).toContainText("Not refreshed");
  await expect(agy.getByText("40%", { exact: true })).toHaveCount(0);
  await agy.getByRole("button", { name: "Refresh usage", exact: true }).click();
  await expect(agy.getByText("40%", { exact: true })).toBeVisible();
  await expect(agy.getByText("Claude models · Weekly Remaining", { exact: true })).toBeVisible();
  await expect(agy.getByText("2030-01-06T00:00:00Z", { exact: true })).toBeVisible();
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
});

for (const provider of providersForDisplay) {
  test(`${provider.title} account usage shows native quota windows and reset times`, async ({
    page,
  }) => {
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    await openProviderDetail(page, provider.title);
    await page.getByRole("button", { name: "Refresh usage", exact: true }).click();

    await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();
    for (const [label, percentage, reset] of provider.rows) {
      await expect(page.getByText(label, { exact: true })).toBeVisible();
      await expect(page.getByText(percentage, { exact: true })).toBeVisible();
      await expect(page.getByText(reset, { exact: true })).toBeVisible();
    }
  });

  test(`${provider.title} account usage keeps the last successful report after refresh failure`, async ({
    page,
  }) => {
    const connection = await connectToDaemon<{
      connect(): Promise<void>;
      close(): Promise<void>;
      patchDaemonConfig(config: {
        providers: Record<string, { failUsage: boolean }>;
      }): Promise<unknown>;
    }>({ connectionIdPrefix: `provider-usage-${provider.id}` });

    try {
      await gotoAppShell(page);
      await openSettings(page);
      await openSettingsHost(page, getServerId());
      await openSettingsHostSection(page, getServerId(), "providers");
      await openProviderDetail(page, provider.title);
      await page.getByRole("button", { name: "Refresh usage", exact: true }).click();

      await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();

      await connection.patchDaemonConfig({ providers: { [provider.id]: { failUsage: true } } });
      await page.getByTestId("provider-detail-back").click();
      await openProviderDetail(page, provider.title);
      await page.getByRole("button", { name: "Refresh usage", exact: true }).click();

      await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();
      for (const [label, percentage] of provider.rows) {
        await expect(page.getByText(label, { exact: true })).toBeVisible();
        await expect(page.getByText(percentage, { exact: true })).toBeVisible();
      }
      await expect(page.getByText(/Fixture .* usage refresh failed/)).toBeVisible();
    } finally {
      await connection.close();
    }
  });
}
