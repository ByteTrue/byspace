import type { DaemonConnection } from "@/daemon/daemon-connection";
import { test, expect } from "../support/fixtures";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { gotoWorkspace } from "../support/helpers/launcher";
import {
  chooseModel,
  reselectModel,
  startWithoutRememberedModel,
  expectCreatedModelAgents,
  expectRememberedModel,
  expectSavedSelection,
} from "../support/helpers/model-memory";
import {
  openGlobalNewWorkspaceComposer,
  submitNewWorkspacePrompt,
} from "../support/helpers/new-workspace";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

test("remembers the selected real Codex model after repeated successful workspace creation", async ({
  page,
}) => {
  test.setTimeout(180_000);
  const workspace = await seedWorkspace({ repoPrefix: "codex-astra-memory-" });
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "codex-astra-memory",
  });
  try {
    await expect
      .poll(
        async () =>
          (await connection.getProvidersSnapshot({ cwd: workspace.repoPath })).entries.find(
            (entry) => entry.provider === "codex",
          )?.status,
        { timeout: 60_000 },
      )
      .toBe("ready");
    let modelId = process.env.E2E_CODEX_MODEL ?? "gpt-6-astra";
    const catalog = await connection.listProviderModels("codex", { cwd: workspace.repoPath });
    expect(catalog.error ?? null).toBeNull();
    const selectedModel = catalog.models?.find(
      (model) => model.id === modelId || modelId.endsWith(`/${model.id}`),
    );
    expect(selectedModel?.id).toBeDefined();
    modelId = selectedModel!.id;
    const label = selectedModel!.label;
    await startWithoutRememberedModel(page);
    await gotoWorkspace(page, workspace.workspaceId);
    await waitForSidebarHydration(page);
    await openGlobalNewWorkspaceComposer(page);
    for (const [index, select] of [chooseModel, reselectModel].entries()) {
      const count = index + 1;
      await test.step(`create workspace ${count} and return`, async () => {
        await select(page, "codex", label);
        await expectSavedSelection(page, "codex", modelId);
        await submitNewWorkspacePrompt(page, "Reply with OK. Do not use tools or change files.");
        await expect(page).toHaveURL(/\/workspace\//);
        await expectCreatedModelAgents(page, connection, "codex", modelId, count);
        await expect(
          page.getByTestId("assistant-message").filter({ hasText: "OK", visible: true }),
        ).toBeVisible({
          timeout: 60_000,
        });
        await openGlobalNewWorkspaceComposer(page);
        await expectSavedSelection(page, "codex", modelId);
        await expectRememberedModel(page, label);
      });
    }
    await page.screenshot({ path: test.info().outputPath("model-remembered.png") });
  } finally {
    await connection.close();
    await workspace.cleanup();
  }
});
