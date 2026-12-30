import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, type Page } from "@playwright/test";
import { test } from "../support/fixtures";
import { openFileExplorer } from "../support/helpers/file-explorer";
import { gotoWorkspace } from "../support/helpers/launcher";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import { onceConfirm } from "../support/helpers/confirm-dialog";
import { pressOutsideMenu } from "../support/helpers/press-outside-menu";

let workspace: SeededWorkspace;

async function failNextDeleteRequest(page: Page): Promise<void> {
  await page.routeWebSocket(daemonWsRoutePattern(), (browserSocket) => {
    const serverSocket = browserSocket.connectToServer();
    browserSocket.onMessage((message) => {
      if (typeof message === "string") {
        const envelope = JSON.parse(message) as {
          message?: { type?: string; cwd?: string; path?: string; requestId?: string };
        };
        if (envelope.message?.type === "fs.entry.delete.request") {
          browserSocket.send(
            JSON.stringify({
              type: "session",
              message: {
                type: "fs.entry.delete.response",
                payload: {
                  cwd: envelope.message.cwd,
                  path: envelope.message.path,
                  success: false,
                  error: "Injected delete failure",
                  requestId: envelope.message.requestId,
                },
              },
            }),
          );
          return;
        }
      }
      serverSocket.send(message);
    });
    serverSocket.onMessage((message) => browserSocket.send(message));
  });
}

async function disconnectNextContextAction(page: Page): Promise<{ wait: () => Promise<void> }> {
  let resolveRequest: (() => void) | undefined;
  const requestSeen = new Promise<void>((resolve) => {
    resolveRequest = resolve;
  });

  await page.routeWebSocket(daemonWsRoutePattern(), (browserSocket) => {
    const serverSocket = browserSocket.connectToServer();
    browserSocket.onMessage((message) => {
      if (typeof message === "string") {
        const envelope = JSON.parse(message) as { message?: { type?: string } };
        const type = envelope.message?.type;
        if (type?.startsWith("fs.entry.") || type === "checkout.discard_changes.request") {
          resolveRequest?.();
          void browserSocket.close({
            code: 1008,
            reason: "Context action connection failed",
          });
          return;
        }
      }
      serverSocket.send(message);
    });
    serverSocket.onMessage((message) => browserSocket.send(message));
  });

  return { wait: () => requestSeen };
}

test.beforeEach(async () => {
  workspace = await seedWorkspace({ repoPrefix: "file-explorer-context-actions-" });
});

test.afterEach(async () => {
  await workspace?.cleanup();
});

test("file explorer rows use muted label color until hover", async ({ page }) => {
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);

  const row = page
    .getByTestId("file-explorer-tree-scroll")
    .getByTestId(/^file-explorer-row-\d+$/)
    .first();
  const name = row.getByTestId(/-name$/);
  const restColor = await name.evaluate((element) => getComputedStyle(element).color);
  await expect(row).toHaveCSS("opacity", "1");
  await expect(name).toHaveCSS("opacity", "1");
  await row.hover();
  await expect(name).not.toHaveCSS("color", restColor);
});

test("creates, renames, copies, and deletes entries through the file explorer", async ({
  context,
  page,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);

  const tree = page.getByTestId("file-explorer-tree-scroll");
  const entry = (name: string) => tree.getByText(name, { exact: true }).first();
  const nameInput = page.getByTestId("file-explorer-name-input");

  await page.getByTestId("files-new-folder").click();
  await expect(nameInput).toBeVisible();
  const draftRow = nameInput.locator("xpath=..");
  const placeholderColor = await nameInput.evaluate(
    (input) => getComputedStyle(input, "::placeholder").color,
  );
  const extraMutedChevronColor = await draftRow
    .locator("svg")
    .evaluate((icon) => getComputedStyle(icon).stroke);
  expect(placeholderColor).toBe(extraMutedChevronColor);
  await nameInput.press("Tab");
  await expect(nameInput).toBeHidden();

  await page.getByTestId("files-new-file").click();
  await nameInput.fill("README.md");
  await nameInput.press("Enter");
  await expect(page.getByText('"README.md" already exists', { exact: true })).toBeVisible();

  const emptyArea = page.getByTestId("files-empty-area");
  await expect(emptyArea).toBeVisible();
  const emptyAreaBounds = await emptyArea.boundingBox();
  expect(emptyAreaBounds).not.toBeNull();
  await emptyArea.click({
    button: "right",
    position: { x: emptyAreaBounds!.width / 2, y: emptyAreaBounds!.height - 24 },
  });
  await expect(page.getByTestId("files-empty-area-new-file")).toBeVisible();
  await page.getByTestId("files-empty-area-new-folder").click();
  await nameInput.fill("folder");
  await nameInput.press("Enter");
  await expect(entry("folder")).toBeVisible();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("folder").click({ button: "right" });
  await page.getByText("New file", { exact: true }).click();
  await nameInput.fill("child.txt");
  await nameInput.press("Enter");
  await expect(entry("child.txt")).toBeVisible();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("folder").click({ button: "right" });
  await page.getByText("New folder", { exact: true }).click();
  await nameInput.fill("nested");
  await nameInput.press("Enter");
  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("nested").click({ button: "right" });
  await page.getByText("New folder", { exact: true }).click();
  await nameInput.fill("deep");
  await nameInput.press("Enter");
  await expect(entry("deep")).toBeVisible();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("folder").click({ button: "right" });
  await page.getByText("Collapse folder", { exact: true }).click();
  await expect(entry("child.txt")).toBeHidden();
  await expect(entry("nested")).toBeHidden();
  await expect(entry("deep")).toBeHidden();

  await entry("folder").click();
  await expect(entry("child.txt")).toBeVisible();
  await expect(entry("nested")).toBeVisible();
  await expect(entry("deep")).toBeHidden();
  await entry("nested").click();
  await expect(entry("deep")).toBeVisible();

  await page.getByTestId("files-new-file").click();
  await nameInput.fill("created.txt");
  await nameInput.press("Enter");
  await expect(entry("created.txt")).toBeVisible();
  await expect(entry("created.txt")).toHaveCSS("user-select", "none");
  await entry("created.txt").dblclick();
  expect(await page.evaluate(() => window.getSelection()?.toString() ?? "")).toBe("");

  const folderRow = entry("folder").locator(
    "xpath=ancestor::*[starts-with(@data-testid, 'file-explorer-row-')][1]",
  );
  const fileRow = entry("created.txt").locator(
    "xpath=ancestor::*[starts-with(@data-testid, 'file-explorer-row-')][1]",
  );
  await expect(folderRow.locator("svg")).toHaveCount(1);
  await expect(fileRow.locator("svg")).toHaveCount(1);
  const gitRow = entry(".git").locator(
    "xpath=ancestor::*[starts-with(@data-testid, 'file-explorer-row-')][1]",
  );
  const collapsedChevronBounds = await gitRow.locator("svg").first().boundingBox();
  const expandedChevronBounds = await folderRow.locator("svg").first().boundingBox();
  const collapsedChevronSlotBounds = await gitRow
    .locator("svg")
    .first()
    .locator("xpath=..")
    .boundingBox();
  const expandedChevronSlotBounds = await folderRow
    .locator("svg")
    .first()
    .locator("xpath=..")
    .boundingBox();
  expect(collapsedChevronBounds).not.toBeNull();
  expect(expandedChevronBounds).not.toBeNull();
  expect(collapsedChevronSlotBounds).not.toBeNull();
  expect(expandedChevronSlotBounds).not.toBeNull();
  const collapsedChevronCenter = collapsedChevronBounds!.x + collapsedChevronBounds!.width / 2;
  const expandedChevronCenter = expandedChevronBounds!.x + expandedChevronBounds!.width / 2;
  expect(collapsedChevronCenter).toBeCloseTo(expandedChevronCenter, 0);
  expect(collapsedChevronCenter).toBeCloseTo(
    collapsedChevronSlotBounds!.x + collapsedChevronSlotBounds!.width / 2,
    0,
  );
  expect(expandedChevronCenter).toBeCloseTo(
    expandedChevronSlotBounds!.x + expandedChevronSlotBounds!.width / 2,
    0,
  );
  const folderLabelBounds = await entry("folder").boundingBox();
  const fileLabelBounds = await entry("created.txt").boundingBox();
  expect(folderLabelBounds).not.toBeNull();
  expect(fileLabelBounds).not.toBeNull();
  expect(fileLabelBounds!.x).toBeCloseTo(folderLabelBounds!.x, 0);

  await folderRow.click();
  await expect(folderRow).toHaveAttribute("aria-selected", "true");
  await expect(entry("child.txt")).toBeHidden();
  await folderRow.click();
  await expect(folderRow).toHaveAttribute("aria-selected", "true");
  await expect(entry("child.txt")).toBeVisible();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("folder").click({ button: "right" });
  await page.getByText("Rename", { exact: true }).click();
  await nameInput.fill("renamed-folder");
  await nameInput.press("Tab");
  await expect(entry("renamed-folder")).toBeVisible();
  await expect(entry("folder")).toBeHidden();
  await expect(entry("child.txt")).toBeVisible();
  const renamedFolderRow = entry("renamed-folder").locator(
    "xpath=ancestor::*[starts-with(@data-testid, 'file-explorer-row-')][1]",
  );
  await expect(renamedFolderRow).toHaveAttribute("aria-selected", "true");

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("created.txt").click({ button: "right" });
  await expect(fileRow).toHaveAttribute("aria-selected", "true");
  await expect(renamedFolderRow).toHaveAttribute("aria-selected", "false");
  const menu = page.getByTestId(/file-explorer-row-\d+-context-menu$/);
  await expect(menu).toBeVisible();

  await page.getByText("Copy path", { exact: true }).click({ button: "right" });
  await expect(menu).toBeVisible();

  await pressOutsideMenu(page, menu, { button: "right" });
  await expect(menu).toBeHidden();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("created.txt").click({ button: "right" });
  await page.getByText("Rename", { exact: true }).click();
  await expect(nameInput).toHaveValue("created.txt");
  await nameInput.press("Escape");
  await expect(entry("created.txt")).toBeVisible();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("created.txt").click({ button: "right" });
  await page.getByText("Rename", { exact: true }).click();
  await nameInput.fill("README.md");
  await nameInput.press("Enter");
  // Toasts stack: the create step's identical error can still be on screen.
  await expect(page.getByText('"README.md" already exists', { exact: true }).last()).toBeVisible();
  await expect(entry("created.txt")).toBeVisible();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("created.txt").click({ button: "right" });
  await page.getByText("Rename", { exact: true }).click();
  await nameInput.fill("renamed.txt");
  await nameInput.press("Tab");
  await expect(entry("renamed.txt")).toBeVisible();
  await expect(entry("created.txt")).toBeHidden();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("renamed.txt").click({ button: "right" });
  await page.getByText("Copy relative path", { exact: true }).click();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe("renamed.txt");

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("renamed.txt").click({ button: "right" });
  const deleteAction = page.getByTestId(/file-explorer-row-\d+-delete$/);
  const deleteLabelColor = await deleteAction
    .getByText("Delete", { exact: true })
    .evaluate((element) => getComputedStyle(element).color);
  await expect(deleteAction.locator("svg")).toHaveCSS("stroke", deleteLabelColor);
  const cancelledConfirmation = new Promise<string>((resolve) => {
    void onceConfirm(page, async (dialog) => {
      const message = dialog.message();
      await dialog.dismiss();
      resolve(message);
    });
  });
  await page.getByText("Delete", { exact: true }).click();
  expect(await cancelledConfirmation).toContain("renamed.txt");
  await expect(entry("renamed.txt")).toBeVisible();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("renamed.txt").click({ button: "right" });
  const confirmation = new Promise<string>((resolve) => {
    void onceConfirm(page, async (dialog) => {
      const message = dialog.message();
      await dialog.accept();
      resolve(message);
    });
  });
  await page.getByText("Delete", { exact: true }).click();
  expect(await confirmation).toContain("renamed.txt");
  await expect(entry("renamed.txt")).toBeHidden();

  await expect(page.getByRole("menu")).toHaveCount(0);

  await entry("renamed-folder").click({ button: "right" });
  const folderConfirmation = new Promise<string>((resolve) => {
    void onceConfirm(page, async (dialog) => {
      const message = dialog.message();
      await dialog.accept();
      resolve(message);
    });
  });
  await page.getByText("Delete", { exact: true }).click();
  expect(await folderConfirmation).toContain("renamed-folder");
  await expect(entry("renamed-folder")).toBeHidden();
  await expect(entry("child.txt")).toBeHidden();
});

test("duplicates files and folders with collision-free names", async ({ page }) => {
  const sourceFilePath = path.join(workspace.repoPath, "duplicate-source.txt");
  const sourceFolderPath = path.join(workspace.repoPath, "duplicate-folder");
  await writeFile(sourceFilePath, "duplicate contents", "utf8");
  await mkdir(sourceFolderPath);
  await writeFile(path.join(sourceFolderPath, "nested.txt"), "nested contents", "utf8");

  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await openFileExplorer(page);

    const tree = page.getByTestId("file-explorer-tree-scroll");
    const entry = (name: string) => tree.getByText(name, { exact: true }).first();

    await expect(page.getByRole("menu")).toHaveCount(0);

    await entry("duplicate-source.txt").click({ button: "right" });
    await page.getByTestId(/file-explorer-row-\d+-duplicate$/).click();
    await expect(entry("duplicate-source copy.txt")).toBeVisible();
    await expect
      .poll(() => readFile(path.join(workspace.repoPath, "duplicate-source copy.txt"), "utf8"))
      .toBe("duplicate contents");

    await expect(page.getByRole("menu")).toHaveCount(0);

    await entry("duplicate-source.txt").click({ button: "right" });
    await page.getByTestId(/file-explorer-row-\d+-duplicate$/).click();
    await expect(entry("duplicate-source copy 2.txt")).toBeVisible();

    await expect(page.getByRole("menu")).toHaveCount(0);

    await entry("duplicate-folder").click({ button: "right" });
    await page.getByTestId(/file-explorer-row-\d+-duplicate$/).click();
    await expect(entry("duplicate-folder copy")).toBeVisible();
    await expect
      .poll(() =>
        readFile(path.join(workspace.repoPath, "duplicate-folder copy", "nested.txt"), "utf8"),
      )
      .toBe("nested contents");
  } finally {
    await Promise.all([
      rm(sourceFilePath, { force: true }),
      rm(path.join(workspace.repoPath, "duplicate-source copy.txt"), { force: true }),
      rm(path.join(workspace.repoPath, "duplicate-source copy 2.txt"), { force: true }),
      rm(sourceFolderPath, { recursive: true, force: true }),
      rm(path.join(workspace.repoPath, "duplicate-folder copy"), { recursive: true, force: true }),
    ]);
  }
});

test("shows an actionable error when the connection drops during creation", async ({ page }) => {
  const disconnect = await disconnectNextContextAction(page);
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);

  await page.getByTestId("files-new-file").click();
  const nameInput = page.getByTestId("file-explorer-name-input");
  await nameInput.fill("disconnected.txt");
  await nameInput.press("Enter");
  await disconnect.wait();

  await expect(page.getByText(/Context action connection failed/i)).toBeVisible({
    timeout: 30_000,
  });
  await expect(
    page.getByTestId("file-explorer-tree-scroll").getByText("disconnected.txt", { exact: true }),
  ).toHaveCount(0);
});

test("keeps an entry visible when deletion fails", async ({ page }) => {
  await failNextDeleteRequest(page);
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);

  const readme = page
    .getByTestId("file-explorer-tree-scroll")
    .getByText("README.md", { exact: true });
  await expect(page.getByRole("menu")).toHaveCount(0);

  await readme.click({ button: "right" });
  const confirmation = new Promise<void>((resolve) => {
    void onceConfirm(page, async (dialog) => {
      await dialog.accept();
      resolve();
    });
  });
  await page.getByText("Delete", { exact: true }).click();
  await confirmation;

  await expect(page.getByText("Injected delete failure", { exact: true })).toBeVisible();
  await expect(readme).toBeVisible();
});

test("retries the current Files filter and reaches match 100", async ({ page }) => {
  await Promise.all(
    Array.from({ length: 100 }, (_, i) =>
      writeFile(path.join(workspace.repoPath, `literal${String(i).padStart(3, "0")}.txt`), "ok"),
    ),
  );
  let fail = true;
  await page.routeWebSocket(daemonWsRoutePattern(), (socket) => {
    const server = socket.connectToServer();
    socket.onMessage((message) => {
      if (fail && typeof message === "string") {
        const request = JSON.parse(message).message;
        if (request?.type === "project.directory.suggest.request" && request.query === "literal") {
          fail = false;
          socket.send(
            JSON.stringify({
              type: "session",
              message: {
                type: "project.directory.suggest.response",
                payload: {
                  requestId: request.requestId,
                  entries: [],
                  directories: [],
                  error: "Search failed",
                },
              },
            }),
          );
          return;
        }
      }
      server.send(message);
    });
    server.onMessage((message) => socket.send(message));
  });
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);
  const field = page.getByTestId("files-filter-input");
  await field.fill("literal");
  await expect(page.getByText("Search failed", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Retry", exact: true }).click();
  await expect(field).toHaveValue("literal");
  const rows = page.getByTestId(/^file-filter-row-/);
  await expect(rows).toHaveCount(100);
  await rows.last().click();
  await expect(page.getByTestId("file-source-editor")).toContainText("ok");
});

test("copies and saves literal siblings from tree and filter after denial", async ({
  page,
  context,
}) => {
  test.skip(process.platform === "win32", "requires distinct trailing spaces");
  const literal = " 雪.txt ";
  const plain = "雪.txt";
  const file = path.join(workspace.repoPath, literal);
  const sibling = path.join(workspace.repoPath, plain);
  await writeFile(file, "selected");
  await writeFile(sibling, "plain");
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);
  const tree = page.getByTestId("file-explorer-tree-scroll");
  const row = tree.getByTestId(/-name$/).filter({ hasText: /^ 雪\.txt $/ });
  await page.evaluate(() => {
    Object.defineProperty(navigator.clipboard, "writeText", {
      configurable: true,
      value: async () => {
        throw new Error("denied");
      },
    });
    Object.defineProperty(document, "execCommand", { configurable: true, value: () => false });
  });
  await row.click({ button: "right" });
  await page.getByText("Copy path", { exact: true }).click();
  await expect(page.getByText("Copy failed", { exact: true })).toBeVisible();
  await expect(page.getByText("Copied Path", { exact: true })).toHaveCount(0);
  await page.evaluate(() => {
    Reflect.deleteProperty(navigator.clipboard, "writeText");
    Reflect.deleteProperty(document, "execCommand");
  });
  await row.click({ button: "right" });
  await page.getByText("Copy path", { exact: true }).click();
  await expect(page.getByText("Copied Path", { exact: true })).toBeVisible();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(file);
  await tree
    .getByTestId(/-name$/)
    .filter({ hasText: /^雪\.txt$/ })
    .click();
  const editor = page
    .getByTestId("file-source-editor")
    .filter({ visible: true })
    .locator(".cm-content");
  await expect(page.getByTestId("workspace-tab-file_" + plain).first()).toBeVisible();
  await expect(editor).toHaveText("plain");
  await editor.fill("plain saved");
  await expect.poll(() => readFile(sibling, "utf8")).toBe("plain saved");
  expect(await readFile(file, "utf8")).toBe("selected");
  await page.getByTestId("files-filter-input").fill("雪");
  const match = page.getByTestId("file-filter-row-" + literal);
  await match.click({ button: "right" });
  await page.getByText("Copy relative path", { exact: true }).click();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(literal);
  await match.click();
  await expect(page.getByTestId("workspace-tab-file_" + literal).first()).toBeVisible();
  await expect(editor).toHaveText("selected");
  await editor.fill("changed");
  await expect.poll(() => readFile(file, "utf8")).toBe("changed");
  expect(await readFile(sibling, "utf8")).toBe("plain saved");
});

test("compact filter closes on opening the selected match", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await gotoWorkspace(page, workspace.workspaceId);
  await page.getByTestId("workspace-explorer-toggle").click();
  const explorer = page.getByTestId("compact-explorer-sidebar");
  await explorer.getByTestId("explorer-tab-files").click();
  await explorer.getByTestId("files-filter-input").fill("README");
  await explorer.getByTestId("file-filter-row-README.md").click();
  await expect(explorer).toBeHidden();
  await expect(
    page.getByTestId("compact-workspace-preview").getByText("Temp Repo", { exact: true }),
  ).toBeVisible();
});

test("ignores a late filter reply and reissues the current query after reconnect", async ({
  page,
}) => {
  const gate = await installDaemonWebSocketGate(page);
  await writeFile(path.join(workspace.repoPath, "former.txt"), "old");
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);
  const field = page.getByTestId("files-filter-input");
  const response = "project.directory.suggest.response";
  gate.holdNextServerMessage(response);
  await field.fill("former");
  await gate.waitForHeldServerMessage(response);
  await field.fill("README");
  const row = page.getByTestId("file-filter-row-README.md");
  await expect(row).toBeVisible();
  gate.releaseHeldServerMessage(response);
  await expect(field).toBeFocused();
  await expect(row).toHaveAttribute("aria-selected", "false");
  await expect(page.getByTestId("file-filter-row-former.txt")).toHaveCount(0);
  await gate.drop();
  const retry = page.getByRole("button", { name: "Retry", exact: true });
  await expect(retry).toBeDisabled();
  await expect(row).toBeVisible();
  await field.fill("newtarget");
  await expect(row).toHaveCount(0);
  await expect(page.getByText("Daemon connection is disconnected", { exact: true })).toBeVisible();
  await writeFile(path.join(workspace.repoPath, "newtarget.txt"), "new");
  gate.restore();
  await expect(page.getByTestId("file-filter-row-newtarget.txt")).toBeVisible({ timeout: 30000 });
  await expect(field).toHaveValue("newtarget");
});

test("retries a download from Files and hands the exact binary to the browser", async ({
  page,
}) => {
  const gate = await installDaemonWebSocketGate(page);
  const name = "雪 report.bin";
  const file = path.join(workspace.repoPath, name);
  const bytes = Buffer.from([0, 255, 1, 128]);
  await writeFile(file, bytes);
  await gotoWorkspace(page, workspace.workspaceId);
  await openFileExplorer(page);
  gate.holdNextConnectionRequest("file.download_token.request");
  await page
    .getByTestId("file-explorer-tree-scroll")
    .getByText(name, { exact: true })
    .click({ button: "right" });
  await page.getByTestId(/file-explorer-row-\d+-download$/).click();
  await gate.waitForHeldConnectionRequest();
  const toast = page.getByTestId("download-toast");
  await expect(toast).toContainText("Starting...");
  await rm(file);
  gate.releaseHeldConnectionRequest();
  await expect(toast).toContainText("Download failed");
  await writeFile(file, bytes);
  const pending = page.waitForEvent("download");
  await toast.getByRole("button", { name: "Retry" }).click();
  const download = await pending;
  expect(download.suggestedFilename()).toBe(name);
  expect(await readFile(await download.path())).toEqual(bytes);
  await expect(toast).toContainText("Sent to browser");
  await gate.drop();
});
