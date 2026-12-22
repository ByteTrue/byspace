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
  await expect(
    page.getByText("Only this model is used. If it fails, BySpace does not try another model"),
  ).toBeVisible();
  await page.getByRole("button", { name: /Select model/ }).click();
}

// A sole available provider opens straight onto its models; multiple providers show the rail first.
async function findMockTenSecondStreamModel(page: Page) {
  const picker = page.getByTestId("combobox-desktop-container");
  const providerRow = picker.getByTestId("model-provider-mock");
  const modelRow = picker.getByTestId("model-row-mock-ten-second-stream");
  await expect(providerRow.or(modelRow)).toBeVisible();
  if (await providerRow.isVisible()) await providerRow.click();
  await expect(modelRow).toBeVisible();
  return modelRow;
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
  const modelRow = await findMockTenSecondStreamModel(page);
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
    const modelRow = await findMockTenSecondStreamModel(page);
    await modelRow.click();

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

test("saves and clears host-wide metadata instructions without overwriting providers", async ({
  page,
}) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previousConfig = await connection.getDaemonConfig();

  try {
    await connection.patchDaemonConfig({
      metadataGeneration: {
        providers: [{ provider: "mock", model: "ten-second-stream" }],
        instructions: "",
      },
    });
    await openMetadataGenerationSettings(page);

    const instructionsRow = page.getByTestId("metadata-generation-instructions-row");
    await expect(instructionsRow).toBeVisible();
    await expect(instructionsRow).toContainText("Instructions");
    await expect(instructionsRow).toContainText("Applied to all generated metadata on this host");

    await instructionsRow.click();
    const sheet = page.getByTestId("metadata-generation-instructions-sheet");
    const input = page.getByTestId("metadata-generation-instructions-input");
    const saveButton = page.getByTestId("metadata-generation-instructions-save");

    await expect(sheet).toBeVisible();
    await expect(saveButton).toBeDisabled();
    await input.fill("Write in Simplified Chinese. Do not use em dashes.");
    await expect(saveButton).toBeEnabled();
    await saveButton.click();

    await expect(sheet).toHaveCount(0);
    await expect
      .poll(async () => (await connection.getDaemonConfig()).config.metadataGeneration)
      .toEqual({
        providers: [{ provider: "mock", model: "ten-second-stream" }],
        instructions: "Write in Simplified Chinese. Do not use em dashes.",
      });

    await page.reload();
    const reloadedRow = page.getByTestId("metadata-generation-instructions-row");
    await expect(reloadedRow).toContainText("Write in Simplified Chinese. Do not use em dashes.");

    await reloadedRow.click();
    await expect(page.getByTestId("metadata-generation-instructions-input")).toHaveValue(
      "Write in Simplified Chinese. Do not use em dashes.",
    );
    await page.getByTestId("metadata-generation-instructions-input").fill("");
    await page.getByTestId("metadata-generation-instructions-save").click();

    await expect(page.getByTestId("metadata-generation-instructions-sheet")).toHaveCount(0);
    await expect
      .poll(async () => (await connection.getDaemonConfig()).config.metadataGeneration)
      .toEqual({
        providers: [{ provider: "mock", model: "ten-second-stream" }],
      });
  } finally {
    try {
      await connection.patchDaemonConfig({
        metadataGeneration: {
          providers: previousConfig.config.metadataGeneration.providers,
          instructions: previousConfig.config.metadataGeneration.instructions ?? "",
        },
      });
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});
