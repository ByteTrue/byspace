import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { writeFile } from "node:fs/promises";
import { expect, test } from "../support/fixtures";
import { getServerId } from "../support/helpers/server-id";
import { gotoAppShell } from "../support/helpers/app";
import { join } from "node:path";

test.use({ e2eWorkerIsolation: "provider-model-freshness" });

test("failed Pi model discovery retains only the previous models until retry", async ({
  page,
}, testInfo) => {
  const scenario = testInfo.outputPath("catalog.json");
  const fixture = join(import.meta.dirname, "../fixtures/provider-models.mjs");
  const setModels = (models: string[]) => writeFile(scenario, JSON.stringify(models));
  await setModels(["Alpha", "Beta"]);
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "model-freshness",
  });
  try {
    await connection.patchDaemonConfig({
      providers: {
        pi: {
          enabled: true,
          command: [process.execPath, fixture, scenario],
          shownModels: ["fixture/Alpha"],
        },
      },
    });
  } finally {
    await connection.close();
  }
  await gotoAppShell(page);
  await page.goto(`/settings/hosts/${getServerId()}/providers/pi`);
  const models = page.getByTestId("provider-models");
  const retry = models.getByTestId("provider-refresh");
  await expect(models).toContainText("Alpha");
  await expect(models).toContainText("Beta");
  await setModels([]);
  await retry.click();
  await expect(models).toContainText("Last successful check");
  await expect(models).toContainText("Alpha");
  await expect(models).toContainText("Beta");
  await expect(models.getByRole("checkbox")).toHaveCount(0);
  await setModels(["Beta"]);
  await retry.click();
  await expect(models).toContainText("No longer available: fixture/Alpha");
  await expect(models.getByTestId("provider-discovered-models")).not.toContainText("Alpha");
  await expect(models.getByRole("checkbox")).toHaveCount(1);
  await expect(models.getByRole("checkbox")).not.toBeChecked();
});
