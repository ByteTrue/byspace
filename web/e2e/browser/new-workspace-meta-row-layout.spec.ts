import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { getE2EDaemonPort } from "../support/helpers/daemon-port";
import {
  openNewWorkspaceComposer,
  openStartingRefPicker,
  selectBranchInPicker,
  selectWorkspaceIsolation,
} from "../support/helpers/new-workspace";
import {
  expectTerminalLaunchSelected,
  fillTerminalPrompt,
  selectLaunchOption,
  terminalPromptInput,
} from "../support/helpers/new-workspace-launch";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

const LONG_HOST_NAME =
  "development-macbook-pro.local-connected-through-a-very-long-private-hostname";
const LONG_BRANCH_NAME =
  "feat/app/add-amoled-theme-with-a-very-long-pull-request-and-branch-description";

function measureControlRightEdges(controls: HTMLElement[]) {
  const measurements: Array<{ label: string | null; right: number }> = [];
  for (const control of controls) {
    const rect = control.getBoundingClientRect();
    measurements.push({ label: control.getAttribute("aria-label"), right: rect.right });
  }
  return measurements;
}

test.describe("New workspace metadata row layout", () => {
  let workspace: SeededWorkspace;

  test.beforeEach(async () => {
    workspace = await seedWorkspace({
      repoPrefix: "new-workspace-layout-",
      repo: { branches: [LONG_BRANCH_NAME] },
    });
  });

  test.afterEach(async () => {
    await workspace?.cleanup();
  });

  test("branch naming is available inside the starting-ref picker without a permanent form row", async ({
    page,
  }) => {
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await selectWorkspaceIsolation(page, "worktree");

    const branchInput = page.getByRole("textbox", { name: "Branch", exact: true });
    await expect(branchInput).toBeHidden();
    await openStartingRefPicker(page);
    await expect(branchInput).toBeVisible();
    await branchInput.fill("feat/explicit-layout");
    await page.keyboard.press("Escape");
    await expect(branchInput).toBeHidden();
    await openStartingRefPicker(page);
    await expect(branchInput).toHaveValue("feat/explicit-layout");
    await page.getByTestId("new-workspace-ref-picker-tab-pull-requests").click();
    await expect(branchInput).toBeVisible();
    await expect(branchInput).toHaveValue("feat/explicit-layout");
  });

  test("starting-ref intent and desktop typing focus follow branch selection", async ({ page }) => {
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await selectWorkspaceIsolation(page, "worktree");
    await openStartingRefPicker(page);
    await selectBranchInPicker(page, LONG_BRANCH_NAME);
    await expect(page.getByTestId("new-workspace-ref-picker-trigger")).toContainText(
      `from ${LONG_BRANCH_NAME}`,
    );
    await expect(
      page.getByRole("textbox", { name: "Message agent...", exact: true }),
    ).toBeFocused();
  });

  test("checkout ignores an invalid branch name saved while branching off", async ({ page }) => {
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await selectWorkspaceIsolation(page, "worktree");
    await openStartingRefPicker(page);
    await page.getByRole("textbox", { name: "Branch", exact: true }).fill("invalid..branch");
    await page.getByTestId("new-workspace-ref-picker-checkout").click();
    await expect(page.getByRole("textbox", { name: "Branch", exact: true })).toBeHidden();
    await selectBranchInPicker(page, LONG_BRANCH_NAME);
    await expect(page.getByTestId("new-workspace-ref-picker-trigger")).toHaveText(LONG_BRANCH_NAME);
    await page.getByTestId("workspace-create-submit").click();
    await expect(page).toHaveURL(/\/workspace\//);
    await expect(page.getByTestId("workspace-header-title")).toContainText(LONG_BRANCH_NAME);
  });

  test("compact context selection leaves the composer unfocused", async ({ page }) => {
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await selectWorkspaceIsolation(page, "worktree");
    await page.setViewportSize({ width: 390, height: 844 });
    await openStartingRefPicker(page);
    await selectBranchInPicker(page, LONG_BRANCH_NAME);
    await expect(
      page.getByRole("textbox", { name: "Message agent...", exact: true }),
    ).not.toBeFocused();
  });

  test("New workspace import preserves the draft when dismissed", async ({ page }) => {
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    const composer = page.getByRole("textbox", { name: "Message agent...", exact: true });
    await composer.fill("Keep this workspace draft");
    const importButton = page.getByTestId("new-workspace-import-session-desktop");
    const composerBox = await page.getByTestId("message-input-root").boundingBox();
    const importBox = await importButton.boundingBox();
    expect(importBox!.y).toBeGreaterThanOrEqual(composerBox!.y + composerBox!.height);
    await importButton.click();
    const sheet = page.getByTestId("import-session-sheet");
    await expect(sheet).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(sheet).toBeHidden();
    await expect(composer).toHaveValue("Keep this workspace draft");

    await selectLaunchOption(page, "terminal");
    await fillTerminalPrompt(page, "echo keep-terminal-draft");
    await importButton.click();
    await expect(sheet).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(sheet).toBeHidden();
    await expectTerminalLaunchSelected(page);
    await expect(terminalPromptInput(page)).toHaveValue("echo keep-terminal-draft");
  });

  test("compact setup uses labeled full-width fields and header import", async ({
    page,
  }, testInfo) => {
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await selectWorkspaceIsolation(page, "worktree");
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.getByRole("heading", { name: "New workspace", exact: true })).toBeHidden();
    const projectField = page.getByTestId("new-workspace-project-picker-trigger");
    await expect(async () => {
      const projectBox = await projectField.boundingBox();
      expect(projectBox).not.toBeNull();
      expect(projectBox!.width).toBeGreaterThan(340);
      expect(projectBox!.height).toBeGreaterThanOrEqual(32);
    }).toPass({ timeout: 5000 });
    const field = page.locator('[data-slot="field"]').filter({ has: projectField });
    await expect(field.getByText("Project", { exact: true })).toBeVisible();
    const importBox = await page.getByTestId("new-workspace-import-session").boundingBox();
    expect(importBox!.y).toBeLessThan(80);
    await page.getByTestId("new-workspace-import-session").click();
    await expect(page.getByTestId("import-session-sheet")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("import-session-sheet")).toBeHidden();
    await page.screenshot({ path: testInfo.outputPath("compact-new-workspace.png") });
  });

  test("long host and branch names stay inside the composer's right rail", async ({ page }) => {
    await page.setViewportSize({ width: 2048, height: 878 });
    await seedSavedSettingsHosts(page, [
      {
        serverId: getServerId(),
        label: LONG_HOST_NAME,
        endpoint: `127.0.0.1:${getE2EDaemonPort()}`,
      },
      {
        serverId: "srv_e2e_layout_offline",
        label: "Offline host",
        endpoint: "127.0.0.1:9",
      },
    ]);

    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await openNewWorkspaceComposer(page, {
      projectKey: workspace.projectKey,
      projectDisplayName: workspace.projectDisplayName,
    });
    await selectWorkspaceIsolation(page, "worktree");
    await openStartingRefPicker(page);
    await selectBranchInPicker(page, LONG_BRANCH_NAME);

    const composer = page.locator('[data-testid="message-input-root"]:visible');
    const metadataRow = page.getByTestId("new-workspace-ref-picker-row");
    await expect(composer).toBeVisible();
    await expect(metadataRow).toBeVisible();

    const [composerBox, controlBoxes] = await Promise.all([
      composer.boundingBox(),
      metadataRow.getByRole("button").evaluateAll(measureControlRightEdges),
    ]);
    expect(composerBox).not.toBeNull();
    const composerRightRail = composerBox!.x + composerBox!.width;

    for (const control of controlBoxes) {
      expect(
        control.right,
        `${control.label ?? "Metadata control"} crossed the composer rail`,
      ).toBeLessThanOrEqual(composerRightRail + 1);
    }
  });
});
