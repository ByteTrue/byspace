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
const providers = ["omp", "muse"] as const;

test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: Object.fromEntries(
        providers.map((provider) => [
          provider,
          {
            command: [process.execPath, helper, "--provider", provider],
            enabled: true,
          },
        ]),
      ),
    },
  },
});

const providersForDisplay = [
  { id: "omp", title: "Oh My Pi", tier: "Fixture Plus", rows: [["5 hour", "37%"]] },
  {
    id: "muse",
    title: "Muse Code",
    tier: "Fixture Muse Pro",
    rows: [
      ["Current window", "42%"],
      ["Weekly", "61%"],
    ],
  },
] as const;

for (const provider of providersForDisplay) {
  test(`${provider.title} account usage shows native quota windows and reset times`, async ({
    page,
  }) => {
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    await openProviderDetail(page, provider.title);

    await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();
    for (const [label, percentage] of provider.rows) {
      await expect(page.getByText(label, { exact: true })).toBeVisible();
      await expect(page.getByText(percentage, { exact: true })).toBeVisible();
      await expect(page.getByText(/2030-01-01T/)).toBeVisible();
    }
    await page.close({ runBeforeUnload: false });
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

      await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();

      await connection.patchDaemonConfig({ providers: { [provider.id]: { failUsage: true } } });
      await page.getByTestId("provider-detail-back").click();
      await openProviderDetail(page, provider.title);

      await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();
      for (const [label, percentage] of provider.rows) {
        await expect(page.getByText(label, { exact: true })).toBeVisible();
        await expect(page.getByText(percentage, { exact: true })).toBeVisible();
      }
      await expect(page.getByText(/Fixture .* usage refresh failed/)).toBeVisible();
    } finally {
      await connection.close();
      await page.close({ runBeforeUnload: false });
    }
  });
}
