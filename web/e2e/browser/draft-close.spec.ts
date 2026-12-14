import type { Page } from "@playwright/test";
import { expect, test } from "../support/fixtures";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import {
  dropFileOnComposer,
  expectAttachmentPill,
  expectComposerDraft,
  fillComposerDraft,
} from "../support/helpers/composer";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";

let workspace: SeededWorkspace;
test.beforeAll(async () => {
  workspace = await seedWorkspace({ repoPrefix: "draft-close-" });
});
test.afterAll(async () => {
  await workspace?.cleanup();
});

async function selectedDraft(page: Page) {
  const selected = page.locator('[data-testid^="workspace-tab-draft_"][aria-selected="true"]');
  const id = await selected.getAttribute("data-testid");
  if (!id) throw new Error("Missing selected draft tab ID");
  return page.getByTestId(id);
}

for (const kind of ["text", "attachment"]) {
  test(`closing a draft with unsent ${kind} requires confirmation`, async ({ page }) => {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    const tab = await selectedDraft(page);
    if (kind === "text") await fillComposerDraft(page, "keep this");
    else {
      await dropFileOnComposer(page, {
        name: "draft.json",
        mimeType: "application/json",
        buffer: Buffer.from("{}"),
      });
      await expectAttachmentPill(page, "composer-file-attachment-pill");
    }
    await tab.click({ button: "middle" });
    await expect(page.getByText("Discard draft?", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Cancel" }).click();
    if (kind === "text") await expectComposerDraft(page, "keep this");
    else await expectAttachmentPill(page, "composer-file-attachment-pill");
    await tab.click({ button: "middle" });
    await page.getByRole("button", { name: "Discard draft" }).click();
    await expect(tab).toHaveCount(0);
    await clickNewChat(page);
    await expectComposerDraft(page, "");
    await expect(page.getByTestId("composer-file-attachment-pill")).not.toBeVisible();
    const cleanTab = await selectedDraft(page);
    await cleanTab.click({ button: "middle" });
    await expect(cleanTab).toHaveCount(0);
  });
}

test("Close other tabs warns about a background draft and cancel keeps it", async ({ page }) => {
  await gotoWorkspace(page, workspace.workspaceId);
  await clickNewChat(page);
  const backgroundTab = await selectedDraft(page);
  await fillComposerDraft(page, "keep on switch");
  await clickNewChat(page);
  await expectComposerDraft(page, "");
  const selected = await selectedDraft(page);
  await selected.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Close other tabs" }).click();
  await expect(page.getByTestId("confirm-dialog")).toContainText("1 unsent draft");
  await page.getByTestId("confirm-dialog-cancel").click();
  await backgroundTab.click();
  await expectComposerDraft(page, "keep on switch");
});
