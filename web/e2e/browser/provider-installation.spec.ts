import { mkdir, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { getServerId } from "../support/helpers/server-id";
import { gotoAppShell } from "../support/helpers/app";

const englishState = path.resolve("../.dev/provider-installation-fixture-en");
const chineseState = path.resolve("../.dev/provider-installation-fixture-zh-CN");
const command = [process.execPath, path.resolve("e2e/fixtures/provider-installation.mjs")];
test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        claude: { enabled: false },
        codex: { enabled: false },
        opencode: { enabled: false },
        pi: { enabled: false },
        copilot: {
          enabled: true,
          extends: "acp",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: englishState },
        },
        "copilot-zh": {
          enabled: true,
          extends: "copilot",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: chineseState },
        },
      },
    },
  },
});
test.afterAll(async () => {
  await rm(englishState, { recursive: true, force: true });
  await rm(chineseState, { recursive: true, force: true });
});

for (const locale of ["en", "zh-CN"]) {
  test.describe(locale, () => {
    test.use({ locale });
    // Separate saved launches also keep the two operation ledgers independent.
    const state = locale === "en" ? englishState : chineseState;
    const provider = locale === "en" ? "copilot" : "copilot-zh";
    test("provider updater retains progress across reload, fails, cancels and retries", async ({
      page,
    }, testInfo) => {
      test.setTimeout(120_000);
      await mkdir(state, { recursive: true });
      await rm(path.join(state, "version"), { force: true });
      await rm(path.join(state, "release"), { force: true });
      await writeFile(path.join(state, "fail"), "1");
      await gotoAppShell(page);
      await page.goto(`/settings/hosts/${getServerId()}/providers/${provider}`);
      const installation = page.getByTestId("provider-installation");
      const operation = page.getByTestId("provider-installation-operation");
      const update = page.getByTestId("provider-installation-update");
      await page.getByTestId("provider-installation-refresh").click();
      await expect(installation).toContainText("1.0.110");
      await expect(installation).toContainText(
        locale === "en" ? "Automatic update checks are not supported" : "不支持自动检查更新",
      );
      await update.click();
      await expect(operation).toContainText("Controlled updater waiting");
      await expect(update).toBeDisabled();
      await page.reload();
      await expect(operation).toContainText("Controlled updater waiting");
      await writeFile(path.join(state, "release"), "1");
      await expect(operation).toContainText("Controlled update failed");
      await expect(operation).toContainText(locale === "en" ? "Update failed" : "更新失败");
      await page.screenshot({ path: testInfo.outputPath(`failure-${locale}.png`) });
      await rm(path.join(state, "release"), { force: true });
      await rm(path.join(state, "fail"), { force: true });
      await update.click();
      await expect(operation).toContainText("Controlled updater waiting");
      await operation
        .getByRole("button", { name: locale === "en" ? "Cancel update" : "取消更新", exact: true })
        .click();
      await expect(operation).toContainText(locale === "en" ? "Update cancelled" : "已取消更新");
      await update.click();
      await expect(operation).toContainText("Controlled updater waiting");
      await writeFile(path.join(state, "release"), "1");
      await expect(operation).toContainText(locale === "en" ? "Update completed" : "更新完成");
      await expect(installation).toContainText("1.0.111");
      await page.screenshot({ path: testInfo.outputPath(`success-${locale}.png`) });
    });
  });
}
