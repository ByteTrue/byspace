import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { getServerId } from "../support/helpers/server-id";
import { seedModelProvider } from "../support/helpers/agent-profiles";
import {
  expectProviderInstalledInSettings,
  leaveProviderDetail,
  openProviderDetail,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { onceConfirm, type ConfirmPrompt } from "../support/helpers/confirm-dialog";

const CUSTOM_PROVIDER = {
  id: "junie",
  name: "Junie",
} as const;

interface ProviderRemovalDaemonConnection {
  connect(): Promise<void>;
  close(): Promise<void>;
  patchDaemonConfig(config: { removeProviders?: string[] }): Promise<unknown>;
  getProvidersSnapshot(): Promise<{
    entries: Array<{ provider: string; source?: "builtin" | "custom" }>;
  }>;
}

async function removeCustomProvider(connection: ProviderRemovalDaemonConnection): Promise<void> {
  await connection.patchDaemonConfig({ removeProviders: [CUSTOM_PROVIDER.id] });
}

async function expectProviderSource(
  connection: ProviderRemovalDaemonConnection,
  source: "custom" | undefined,
): Promise<void> {
  await expect
    .poll(async () => {
      const snapshot = await connection.getProvidersSnapshot();
      return snapshot.entries.find((entry) => entry.provider === CUSTOM_PROVIDER.id)?.source;
    })
    .toBe(source);
}

async function clickRemoveProviderAndAcceptWarning(page: Page): Promise<ConfirmPrompt> {
  let warning: ConfirmPrompt | undefined;
  const answered = onceConfirm(page, (dialog) => {
    warning = dialog;
    expect(dialog.message()).toContain(`Remove ${CUSTOM_PROVIDER.name}?`);
    expect(dialog.message()).toContain("This deletes the provider entry from config.json.");
    void dialog.accept();
  });
  await page.getByTestId("provider-remove").click();
  await answered;
  if (!warning) {
    throw new Error("Expected a provider removal confirmation dialog, but none was shown.");
  }
  return warning;
}

test.describe("provider removal", () => {
  test("removes a custom provider from Settings", async ({ page }) => {
    test.setTimeout(120_000);
    const connection = await connectToDaemon<ProviderRemovalDaemonConnection>({
      connectionIdPrefix: "provider-removal-e2e",
    });

    // Adding a provider is a daemon-config write now: Settings only hands out the setup prompt.
    const seed = await seedModelProvider({
      id: CUSTOM_PROVIDER.id,
      label: CUSTOM_PROVIDER.name,
      models: [{ id: "junie-test", label: "Junie test", description: "Junie test model" }],
    });

    try {
      await gotoAppShell(page);
      await openSettings(page);
      await openSettingsHost(page, getServerId());
      await openSettingsHostSection(page, getServerId(), "providers");

      await openProviderDetail(page, "Claude");
      await expect(page.getByTestId("provider-remove")).toHaveCount(0);
      await leaveProviderDetail(page);

      await expectProviderInstalledInSettings(page, CUSTOM_PROVIDER.name);
      await expectProviderSource(connection, "custom");

      await openProviderDetail(page, CUSTOM_PROVIDER.name);
      await expect(page.getByTestId("provider-remove")).toBeVisible();
      await clickRemoveProviderAndAcceptWarning(page);
      await expect(page.getByTestId("provider-list")).toBeVisible();

      await expect(
        page.getByRole("button", {
          name: `${CUSTOM_PROVIDER.name} provider details`,
          exact: true,
        }),
      ).toHaveCount(0);
      await expectProviderSource(connection, undefined);
    } finally {
      await seed.restore().catch(() => undefined);
      await removeCustomProvider(connection).catch(() => undefined);
      await connection.close().catch(() => undefined);
    }
  });
});
