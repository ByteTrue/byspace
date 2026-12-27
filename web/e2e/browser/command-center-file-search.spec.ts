import { execFileSync } from "node:child_process";
import { rename } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "../support/fixtures";
import { openCommandCenter, commandCenterRows } from "../support/helpers/command-center";
import {
  delayDirectorySuggestionResponses,
  expectOneLineTruncatedFileResult,
  expectStableCommandCenterLayout,
  failSearchRequests,
  holdSearchReplies,
  startCommandCenterLayoutObservation,
} from "../support/helpers/command-center-file-search";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { expectFileTabOpen } from "../support/helpers/file-explorer";
import { gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";

const FILE_PATH =
  "packages/app/src/command-center/features/workspace-file-search/layout-stability/needle-layout-stability-command-center.tsx";
const FILE_NAME = "needle-layout-stability-command-center.tsx";
const FILE_DIRECTORY =
  "packages/app/src/command-center/features/workspace-file-search/layout-stability";

function byspaceSizedFiles(): Array<{ path: string; content: string }> {
  const files = Array.from({ length: 120 }, (_, index) => ({
    path: `packages/app/src/features/feature-${String(index).padStart(3, "0")}/index.ts`,
    content: `export const feature${index} = ${index};\n`,
  }));
  files.push({ path: FILE_PATH, content: "export const layoutNeedle = true;\n" });
  return files;
}

async function seedMatchingWorkspaces(count: number): Promise<SeededWorkspace[]> {
  return Promise.all(
    Array.from({ length: count }, async (_, index) => {
      const workspace = await seedWorkspace({
        repoPrefix: `command-center-file-search-error-${String(index).padStart(2, "0")}-`,
      });
      const branch = `home-failure-${String(index).padStart(2, "0")}`;
      execFileSync("git", ["checkout", "-b", branch], {
        cwd: workspace.repoPath,
        stdio: "ignore",
      });
      const refreshed = await workspace.connection.workspaceGit.checkoutRefresh(workspace.repoPath);
      if (!refreshed.success) {
        throw new Error(`Failed to refresh checkout: ${JSON.stringify(refreshed.error)}`);
      }
      return workspace;
    }),
  );
}

// Runs in the page (locator.evaluate), so it stands alone. A cancelled animation rejects
// `finished`; that one is over too.
function waitForDialogAnimations(element: Element): Promise<unknown> {
  const dialog = element.closest('[role="dialog"]') ?? element;
  return Promise.all(
    dialog.getAnimations().map((animation) => animation.finished.catch(() => undefined)),
  );
}

test.use({
  userAgent:
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/145.0 Safari/537.36",
});

test("Files recovers the same query after disconnecting during and after search", async ({
  page,
}) => {
  const gate = await installDaemonWebSocketGate(page);
  const seeded = await seedWorkspace({
    repoPrefix: "reconnect-files-",
    repo: {
      files: [
        { path: "nebula-b.ts", content: "" },
        { path: "nebula-a.ts", content: "" },
      ],
    },
  });
  try {
    await gotoWorkspace(page, seeded.workspaceId);
    await page.keyboard.press("Meta+P");
    const panel = page.getByTestId("command-center-panel");
    const input = panel.getByTestId("command-center-input");
    const rows = commandCenterRows(panel);
    const selected = commandCenterRows(panel, { selected: true });
    const failure = panel.getByTestId("command-center-file-search-error");
    async function disconnect() {
      await gate.drop();
      await gate.waitForBlockedConnection();
      await expect(failure).toHaveText("Could not search files.");
      await expect(rows).toHaveCount(0);
      await input.press("Enter");
      await expect(input).toBeFocused();
      await expect(page.getByTestId("workspace-tab-file_nebula-a.ts")).toHaveCount(0);
    }

    await input.fill("nebula-a");
    await expect(selected).toHaveText("nebula-a.ts");
    gate.holdNextServerMessage("project.directory.suggest.response");
    await input.fill("nebula");
    await gate.waitForHeldServerMessage();
    await expect(rows).toBeDisabled();
    await disconnect();
    gate.restore();
    await expect(rows).toHaveText(["nebula-a.ts", "nebula-b.ts"]);
    await expect(failure).toHaveCount(0);
    await expect(selected).toHaveText("nebula-a.ts");

    await disconnect();
    await rename(join(seeded.repoPath, "nebula-a.ts"), join(seeded.repoPath, "nebula-c.ts"));
    gate.holdNextConnectionRequest("project.directory.suggest.request");
    gate.restore();
    await gate.waitForHeldConnectionRequest();
    await expect(input).toHaveValue("nebula");
    await expect(panel.getByTestId("command-center-file-search-loading")).toBeVisible();
    await expect(rows).toHaveCount(0);
    gate.releaseHeldConnectionRequest();
    await expect(rows).toHaveText(["nebula-b.ts", "nebula-c.ts"]);
    await expect(failure).toHaveCount(0);
    await expect(selected).toHaveText("nebula-b.ts");
    await input.press("Enter");
    await expectFileTabOpen(page, "nebula-b.ts");
  } finally {
    gate.restore();
    await seeded.cleanup();
  }
});

test("Files refreshes an in-flight query on an immediate reconnect", async ({ page }) => {
  const gate = await installDaemonWebSocketGate(page);
  const workspace = await seedWorkspace({
    repoPrefix: "quick-files-",
    repo: { files: [{ path: "meteor-old.ts", content: "" }] },
  });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await page.keyboard.press("Meta+P");
    const panel = page.getByTestId("command-center-panel");
    const input = panel.getByTestId("command-center-input");
    const selected = commandCenterRows(panel, { selected: true });
    await input.fill("meteor-old");
    await expect(selected).toHaveText("meteor-old.ts");
    gate.holdNextServerMessage("project.directory.suggest.response");
    await input.fill("meteor");
    await gate.waitForHeldServerMessage();
    await rename(
      join(workspace.repoPath, "meteor-old.ts"),
      join(workspace.repoPath, "meteor-new.ts"),
    );
    await gate.drop();
    gate.holdNextConnectionRequest("project.directory.suggest.request");
    gate.restore();
    await gate.waitForHeldConnectionRequest();
    await expect(panel.getByTestId("command-center-file-search-loading")).toBeVisible();
    await expect(commandCenterRows(panel)).toHaveCount(0);
    gate.releaseHeldConnectionRequest();
    await expect(selected).toHaveText("meteor-new.ts");
    await input.press("Enter");
    await expectFileTabOpen(page, "meteor-new.ts");
  } finally {
    gate.restore();
    await workspace.cleanup();
  }
});

test("obsolete files are not offered while newer results load or after reversed replies", async ({
  page,
}) => {
  const seeded = await seedWorkspace({
    repoPrefix: "reverse-files-",
    repo: {
      files: [
        { path: "quasar.ts", content: "// first" },
        { path: "nebula.ts", content: "// second" },
      ],
    },
  });
  try {
    const takeReply = await holdSearchReplies(page, "project.directory.suggest.response");
    await gotoWorkspace(page, seeded.workspaceId);
    const panel = await openCommandCenter(page);
    const input = panel.getByTestId("command-center-input");
    const first = commandCenterRows(panel, { name: "quasar.ts", exact: true });
    const second = commandCenterRows(panel, { name: "nebula.ts", exact: true });
    await input.fill("quasar");
    (await takeReply())();
    await expect(first).toBeVisible();
    await input.fill("home");
    const releaseOld = await takeReply();
    await expect(commandCenterRows(panel, { name: "Home", exact: true })).toBeVisible();
    expect(await first.isVisible()).toBe(false);
    await input.fill("nebula");
    (await takeReply())();
    await expect(second).toBeVisible();
    releaseOld();
    await expect(panel.getByTestId("command-center-file-search-loading")).toBeHidden();
    await expect(second).toBeVisible();
  } finally {
    await seeded.cleanup();
  }
});

test("workspace file search stays geometrically stable through delayed loading and results", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const seeded = await seedWorkspace({
    repoPrefix: "command-center-file-search-",
    repo: { files: byspaceSizedFiles() },
  });

  try {
    await delayDirectorySuggestionResponses(page, 800);
    await gotoWorkspace(page, seeded.workspaceId);
    await page.keyboard.press("Meta+P");

    const panel = page.getByTestId("command-center-panel");
    await expect(panel).toBeVisible({ timeout: 30_000 });
    // The Files scope chip: Meta+P opens the command center on its file search.
    await expect(panel.getByRole("button", { name: "Files" })).toBeVisible();
    await startCommandCenterLayoutObservation(page);

    await panel.getByTestId("command-center-input").fill(FILE_NAME);
    const row = commandCenterRows(panel, {
      name: `${FILE_NAME} ${FILE_DIRECTORY}`,
    });
    await expect(row).toBeVisible({ timeout: 30_000 });
    await expectOneLineTruncatedFileResult(row, {
      filename: FILE_NAME,
      path: FILE_DIRECTORY,
    });

    await panel.getByTestId("command-center-input").fill("needle-layout");
    await page.waitForTimeout(150);
    expect(await row.isVisible()).toBe(true);
    await expect(panel.getByTestId("command-center-file-search-loading")).toBeVisible();
    await expect(panel.getByText("Searching files...", { exact: true })).toHaveCount(0);
    await expect(panel.getByTestId("command-center-file-search-loading")).toBeHidden();
    await expectStableCommandCenterLayout(page);

    await row.click();
    await expectFileTabOpen(page, FILE_PATH);
  } finally {
    await seeded.cleanup();
  }
});

test("dropping the files scope leaves the search row the same height", async ({ page }) => {
  const seeded = await seedWorkspace({
    repoPrefix: "command-center-file-search-scope-",
  });

  try {
    await gotoWorkspace(page, seeded.workspaceId);
    await page.keyboard.press("Meta+P");

    const panel = page.getByTestId("command-center-panel");
    await expect(panel).toBeVisible({ timeout: 30_000 });
    // The dialog zooms in as it opens; measure once it has.
    await panel.evaluate(waitForDialogAnimations);
    const header = panel.getByTestId("command-center-header");
    const scoped = await header.boundingBox();

    await page.getByTestId("command-center-files-scope").click();
    await expect(page.getByTestId("command-center-files-scope")).toHaveCount(0);
    const unscoped = await header.boundingBox();

    expect(scoped?.height).toBe(unscoped?.height);
  } finally {
    await seeded.cleanup();
  }
});

test.describe("localized file search", () => {
  test.use({ locale: "zh-CN", viewport: { width: 320, height: 640 } });
  test("file search failure keeps local actions and clears on successful retry", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({
      repoPrefix: "file-retry-",
      repo: { files: [{ path: "nebula.ts", content: "// result" }] },
    });
    try {
      await failSearchRequests(page, "project.directory.suggest.request", "首页");
      await gotoWorkspace(page, seeded.workspaceId);
      await page.getByRole("button", { name: "打开菜单", exact: true }).click();
      const panel = await openCommandCenter(page);
      const input = panel.getByTestId("command-center-input");
      const failure = panel.getByTestId("command-center-file-search-error");
      await input.fill("首页");
      await expect(failure).toHaveText("无法搜索文件。");
      await expect(commandCenterRows(panel, { name: "首页", exact: true })).toBeVisible();
      await expect(panel.getByTestId("command-center-file-search-loading")).toBeHidden();
      await input.fill("nebula");
      await expect(commandCenterRows(panel, { name: "nebula.ts", exact: true })).toBeVisible();
      await expect(failure).toHaveCount(0);
    } finally {
      await seeded.cleanup();
    }
  });
});

test("unscoped command search keeps commands visible and reports file-search failures", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const seeded = await seedMatchingWorkspaces(9);

  try {
    await failSearchRequests(page, "project.directory.suggest.request");
    await gotoWorkspace(page, seeded[0].workspaceId);
    const panel = await openCommandCenter(page);
    await panel.getByTestId("command-center-input").fill("home");

    await expect(commandCenterRows(panel, { name: "Home", exact: true })).toBeVisible();
    await expect(commandCenterRows(panel, { name: /home-failure-08/ })).toBeVisible();
    await expect(panel.getByTestId("command-center-file-search-error")).toHaveText(
      "Could not search files.",
    );
    await expect(panel.getByTestId("command-center-file-search-error")).toBeInViewport({
      ratio: 1,
    });
    await expect(panel.getByText("No matches", { exact: true })).toHaveCount(0);
  } finally {
    await Promise.allSettled(seeded.map((workspace) => workspace.cleanup()));
  }
});
