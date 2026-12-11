import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { getServerId } from "../support/helpers/server-id";
import { connectNewWorkspaceDaemonConnection } from "../support/helpers/new-workspace";
import {
  expectSettingsHeader,
  openHostSection,
  openSettingsHost,
} from "../support/helpers/settings";

async function openMetadataGenerationSettings(page: Page) {
  const serverId = getServerId();
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, serverId);
  await openHostSection(page, serverId, "workspaces");
  await expectSettingsHeader(page, "Workspaces");
  await expect(page.getByTestId("metadata-generation-settings")).toBeVisible();
}

async function openManualMetadataModelPicker(page: Page) {
  await page.getByRole("tab", { name: "Manual", exact: true }).click();
  await page.getByRole("button", { name: /Select model/ }).click();
}

test("chooses a metadata model and can return to automatic selection", async ({
  page,
}, testInfo) => {
  await openMetadataGenerationSettings(page);

  // The section explains itself through the header's info tooltip, not a paragraph.
  await expect(page.getByTestId("metadata-generation-settings-info")).toHaveAccessibleName(
    "About Metadata generation",
  );
  await expect(page.getByRole("tab", { name: "Automatic", exact: true })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await page.screenshot({
    path: testInfo.outputPath("metadata-automatic.png"),
    fullPage: true,
  });

  await openManualMetadataModelPicker(page);
  const picker = page.getByTestId("combobox-desktop-container");
  await picker.getByTestId("model-provider-mock").click();
  const modelRow = picker.getByTestId("model-row-mock-ten-second-stream");
  await expect(modelRow).toBeVisible();
  await page.screenshot({
    path: testInfo.outputPath("metadata-model-picker.png"),
    fullPage: true,
  });
  await modelRow.click();

  await expect(
    page.getByRole("button", { name: "Select model (Ten second stream)", exact: true }),
  ).toBeVisible();
  await page.reload();
  await expect(page.getByRole("tab", { name: "Manual", exact: true })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(
    page.getByRole("button", { name: "Select model (Ten second stream)", exact: true }),
  ).toBeVisible();
  await page.screenshot({
    path: testInfo.outputPath("metadata-manual-persisted.png"),
    fullPage: true,
  });

  await page.getByRole("tab", { name: "Automatic", exact: true }).click();
  await page.reload();

  await expect(page.getByRole("tab", { name: "Automatic", exact: true })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(
    page.getByRole("button", { name: "Select model (Ten second stream)", exact: true }),
  ).toHaveCount(0);
});

test("replaces only the first configured metadata model", async ({ page }) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previousConfig = await connection.getDaemonConfig();

  try {
    await connection.patchDaemonConfig({
      metadataGeneration: {
        providers: [
          { provider: "mock", model: "five-minute-stream" },
          { provider: "mock", model: "thirty-minute-stream" },
        ],
      },
    });
    await openMetadataGenerationSettings(page);

    await expect(page.getByRole("tab", { name: "Manual", exact: true })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await openManualMetadataModelPicker(page);
    const picker = page.getByTestId("combobox-desktop-container");
    await picker.getByTestId("model-provider-mock").click();
    await picker.getByTestId("model-row-mock-ten-second-stream").click();

    await expect
      .poll(async () => (await connection.getDaemonConfig()).config.metadataGeneration.providers)
      .toEqual([
        { provider: "mock", model: "ten-second-stream" },
        { provider: "mock", model: "thirty-minute-stream" },
      ]);
  } finally {
    try {
      await connection.patchDaemonConfig({
        metadataGeneration: {
          providers: previousConfig.config.metadataGeneration.providers,
        },
      });
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});
