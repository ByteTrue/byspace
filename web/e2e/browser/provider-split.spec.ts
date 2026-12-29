import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { getServerId } from "../support/helpers/server-id";

test("Providers keeps the list beside the editor at 1240px", async ({ page }) => {
  await page.setViewportSize({ width: 1240, height: 900 });
  await gotoAppShell(page);
  await page.goto(`/settings/hosts/${getServerId()}/providers`);
  await page.getByTestId("provider-row-claude").click();
  const editor = page.getByTestId("provider-detail-claude");
  await expect(editor).toBeVisible();
  const list = page.getByTestId("provider-list");
  await expect(list).toBeVisible();
  await expect(list).toHaveCSS("width", "360px");
  expect(await list.evaluate((element) => element.getBoundingClientRect().right)).toBeLessThan(
    await editor.evaluate((element) => element.getBoundingClientRect().left),
  );

  const current = list.getByRole("listitem").and(page.locator('[aria-current="page"]'));
  await expect(current).toContainText("Claude");
  await page.getByTestId("provider-row-codex").click();
  await expect(page).toHaveURL(/\/providers\/codex$/);
  await expect(page.getByTestId("provider-detail-title")).toHaveText("Codex");
  await expect(current).toContainText("Codex");
  await page.setViewportSize({ width: 1239, height: 900 });
  await expect(list).toBeHidden();
  await expect(page.getByTestId("provider-detail-codex")).toBeVisible();
  await page.getByTestId("provider-detail-back").click();
  await expect(page).toHaveURL(/\/providers$/);
  await expect(list).toBeVisible();
});

test("resizing Providers keeps the model search composition and list position", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 320 });
  await gotoAppShell(page);
  await page.goto(`/settings/hosts/${getServerId()}/providers/mock`);
  const list = page.getByTestId("provider-list-pane");
  await expect(page.getByTestId("provider-row-pi")).toBeVisible();
  await list.evaluate((element) => (element.scrollTop = 80));
  await expect(list).toHaveJSProperty("scrollTop", 80);
  const search = page.getByTestId("provider-settings-search");
  await search.fill("draft ");
  const client = await page.context().newCDPSession(page);
  await client.send("Input.imeSetComposition", { text: "草", selectionStart: 1, selectionEnd: 1 });
  await expect(search).toHaveValue("draft 草");
  for (const width of [1239, 390]) {
    await page.setViewportSize({ width, height: 320 });
    await expect(list).toBeHidden();
    await expect(search).toBeFocused();
    await expect(search).toHaveValue("draft 草");
  }
  await page.setViewportSize({ width: 1240, height: 320 });
  await expect(list).toBeVisible();
  await expect(list).toHaveJSProperty("scrollTop", 80);
  await client.send("Input.insertText", { text: "草稿" });
  await expect(search).toHaveValue("draft 草稿");
});

test("Add provider retains its search when the list collapses", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await gotoAppShell(page);
  await page.goto(`/settings/hosts/${getServerId()}/providers/claude`);
  await page.getByTestId("providers-add").click();
  const search = page.getByTestId("add-provider-search");
  await search.fill("synthetic");
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByTestId("provider-list")).toBeHidden();
  await expect(search).toHaveValue("synthetic");
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(page.getByTestId("provider-list")).toBeVisible();
  await expect(search).toHaveValue("synthetic");
});
