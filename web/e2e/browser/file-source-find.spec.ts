import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { closeCommandCenter, openCommandCenter } from "../support/helpers/command-center";
import { openFileExplorer, openFileFromExplorer } from "../support/helpers/file-explorer";
import { pressDirectNewTabShortcut } from "../support/helpers/launcher";

const shortcut = "ControlOrMeta+f";

test("Find from outside the editor searches the active read-only Source pane", async ({
  page,
  withWorkspace,
}) => {
  const workspace = await withWorkspace({ prefix: "file-source-find-" });
  const editablePath = path.join(workspace.repoPath, "editable.md");
  const readonlyPath = path.join(workspace.repoPath, "readonly.txt");
  const readonlyText = "a.b\n" + ("padding ".repeat(8) + "\n").repeat(19_000) + "a.b\n";
  await writeFile(editablePath, "editable a.b\n");
  await writeFile(readonlyPath, readonlyText);
  await page.setViewportSize({ width: 1440, height: 900 });
  await workspace.navigateTo();
  await openFileExplorer(page);
  await openFileFromExplorer(page, "editable.md");
  await page.getByRole("tab", { name: "Source", exact: true }).click();
  const readonlyTab = page.getByTestId("workspace-tab-file_readonly.txt");
  await page
    .getByTestId("file-explorer-tree-scroll")
    .getByText("readonly.txt", { exact: true })
    .click({ button: "right" });
  await page.getByRole("menuitem", { name: "Open to the side", exact: true }).click();
  const panes = page.getByTestId("workspace-file-pane").filter({ visible: true });
  await expect(panes).toHaveCount(2);
  const readonly = panes.filter({ has: page.locator('.cm-content[contenteditable="false"]') });
  const source = readonly.locator(".cm-content");
  await expect(source).toBeVisible();
  const find = readonly.getByRole("textbox", { name: "Find in source", exact: true });
  await readonlyTab.click();
  const overlay = await openCommandCenter(page);
  await page.keyboard.press(shortcut);
  await expect(overlay).toBeVisible();
  await expect(find).toHaveCount(0);
  await closeCommandCenter(page);

  const filter = page.getByTestId("files-filter-input");
  await filter.press(shortcut);
  await expect(filter).toBeFocused();
  await expect(find).toHaveCount(0);

  await readonlyTab.click();
  await readonlyTab.evaluate((tab) => {
    function consumeFind(event: Event) {
      if (!(event instanceof KeyboardEvent) || event.key !== "f") return;
      event.preventDefault();
      tab.removeEventListener("keydown", consumeFind);
    }
    tab.addEventListener("keydown", consumeFind);
  });
  await readonlyTab.press(shortcut);
  await expect(find).toHaveCount(0);

  await page.keyboard.press(shortcut);
  await expect(find).toBeFocused();
  await expect(page.getByRole("textbox", { name: "Find in source", exact: true })).toHaveCount(1);

  await find.fill("missing");
  await expect(readonly.getByRole("status")).toHaveText("No matches");
  await find.fill("padding");
  await expect(readonly.getByRole("status")).toHaveText("1 of 10000+");
  await find.fill("a.b");
  await find.press("Enter");
  await expect(readonly.getByRole("status")).toHaveText("1 of 2");
  await find.dispatchEvent("keydown", { key: "Enter", isComposing: true });
  await expect(readonly.getByRole("status")).toHaveText("1 of 2");
  await find.press("Shift+Enter");
  await expect(readonly.getByRole("status")).toHaveText("2 of 2");
  await expect(readonly.locator(".cm-searchMatch-selected")).toBeInViewport();
  await find.press("Enter");
  await expect(readonly.getByRole("status")).toHaveText("1 of 2");
  await readonly.getByRole("button", { name: "Previous match", exact: true }).click();
  await expect(readonly.getByRole("status")).toHaveText("2 of 2");
  await readonly.getByRole("button", { name: "Next match", exact: true }).click();
  await expect(readonly.getByRole("status")).toHaveText("1 of 2");
  await expect(readonly.getByRole("button", { name: /replace/i })).toHaveCount(0);
  await find.dispatchEvent("keydown", { key: "Escape", isComposing: true });
  await expect(find).toBeVisible();
  await find.press("Escape");
  await expect(find).toHaveCount(0);
  await expect(source).toBeFocused();
  await expect.poll(() => source.evaluate(() => window.getSelection()?.toString())).toBe("a.b");
  expect(await readFile(readonlyPath, "utf8")).toBe(readonlyText);

  const editableTab = page.getByTestId("workspace-tab-file_editable.md");
  const visibleFind = page
    .getByRole("textbox", { name: "Find in source", exact: true })
    .filter({ visible: true });
  await editableTab.click();
  await page.keyboard.press(shortcut);
  await expect(visibleFind).toBeFocused();
  await expect(find).toHaveCount(0);
  await pressDirectNewTabShortcut(page, "a");
  await expect(page.getByTestId("message-input-root").filter({ visible: true })).toBeVisible();
  await expect(editableTab).toBeVisible();
  await page.keyboard.press(shortcut);
  await expect(visibleFind).toHaveCount(0);

  await editableTab.click();
  await panes
    .filter({ has: page.locator('.cm-content[contenteditable="true"]') })
    .getByRole("tab", { name: "Preview", exact: true })
    .click();
  const preview = page.getByTestId("file-markdown-preview").filter({ visible: true });
  await expect(preview.getByText("editable a.b", { exact: true })).toBeVisible();
  await expect(page.getByLabel("Source editor for editable.md")).toBeHidden();
  await page.keyboard.press(shortcut);
  await expect(visibleFind).toHaveCount(0);
});

test("editable Source seeds a literal selection and undoes both replacement actions", async ({
  page,
  withWorkspace,
}) => {
  const workspace = await withWorkspace({ prefix: "editable-source-find-" });
  const filePath = path.join(workspace.repoPath, "edit.txt");
  const text = "a.b\naxb\na.b\na.b\n";
  await writeFile(filePath, text);
  await workspace.navigateTo();
  await openFileExplorer(page);
  await openFileFromExplorer(page, "edit.txt");
  const pane = page.getByTestId("workspace-file-pane").filter({ visible: true });
  const source = pane.locator(".cm-content");
  await expect(source).toHaveAttribute("contenteditable", "true");
  await source.press("ControlOrMeta+Home");
  await source.press("Shift+End");
  await source.press(shortcut);

  const find = pane.getByRole("textbox", { name: "Find in source", exact: true });
  await expect(find).toBeFocused();
  await expect(find).toHaveValue("a.b");
  await expect(pane.getByRole("status").filter({ hasText: "1 of 3" })).toBeVisible();
  await find.press("Escape");
  await source.press("ControlOrMeta+a");
  await source.press(shortcut);
  await expect(find).toHaveValue("a.b");
  await find.fill("a.");
  await find.fill("a.b");

  await pane.getByRole("button", { name: "Toggle Replace", exact: true }).click();
  await pane.getByRole("textbox", { name: "Replacement text", exact: true }).fill("done");
  await pane.getByRole("button", { name: "Replace", exact: true }).click();
  await expect(source.locator(".cm-line").first()).toHaveText("done");
  await expect(pane.getByRole("status").filter({ hasText: "1 of 2" })).toBeVisible();
  await pane.getByRole("button", { name: "Replace All", exact: true }).click();
  await expect(source.locator(".cm-line")).toHaveText(["done", "axb", "done", "done", ""]);
  await pane.getByRole("button", { name: "Close Find", exact: true }).click();
  await expect(source).toBeFocused();
  await source.press("ControlOrMeta+s");
  await expect.poll(() => readFile(filePath, "utf8")).toBe("done\naxb\ndone\ndone\n");

  await source.press("ControlOrMeta+z");
  await expect(source.locator(".cm-line")).toHaveText(["done", "axb", "a.b", "a.b", ""]);
  await source.press("ControlOrMeta+z");
  await expect(source.locator(".cm-line")).toHaveText(["a.b", "axb", "a.b", "a.b", ""]);
  await source.press("ControlOrMeta+s");
  await expect.poll(() => readFile(filePath, "utf8")).toBe(text);
});
