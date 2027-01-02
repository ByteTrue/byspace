import { expect } from "@playwright/test";

// Exercise the packed Web UI with touch input. Native OS gestures are tested separately.
export async function checkCompact({ page, cli, root }) {
  const button = (name) => page.getByRole("button", { name, exact: true });
  const phone = page.getByTestId("sidebar-floating-controls");
  const open = button("Open menu");
  const title = "Compact QA";
  const { workspaceId } = cli(
    "workspace",
    "create",
    "--path",
    root,
    "--isolation",
    "local",
    "--title",
    title,
  );
  if (await open.isVisible()) await open.tap();
  await expect(phone).toBeInViewport();
  await phone.getByTestId("sidebar-more").tap();
  const sheet = page.getByTestId("sidebar-more-sheet-content");
  await expect(sheet.getByRole("menuitem", { name: "Archived" })).toBeInViewport();
  await page.keyboard.press("Escape");
  await expect(sheet).toBeHidden();
  await button(title).tap();
  await expect(page).toHaveURL(new RegExp("/workspace/" + workspaceId));
  await expect(open).toBeInViewport();
  await page.mouse.move(382, 422);
  await page.mouse.down();
  await page.mouse.move(350, 422, { steps: 4 });
  await page.mouse.move(117, 422, { steps: 12 });
  await page.mouse.up();
  const explorer = page.getByTestId("workspace-explorer-sidebar");
  const close = explorer.getByRole("button", { name: "Close Explorer sidebar", exact: true });
  await expect(close).toBeInViewport();
  await close.tap();
  await expect(close).not.toBeInViewport();
  await page.setViewportSize({ width: 1280, height: 800 });
  await expect(phone).toBeHidden();
  await expect(page.getByTestId("sidebar-footer")).toBeInViewport();
  await expect(button(title)).toBeInViewport();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(open).toBeInViewport();
  await open.tap();
  await expect(phone).toBeInViewport();
  await expect(button(title)).toBeInViewport();
  console.log(
    "PASS compact touch menu, workspace selection, Explorer edge drag and wide-to-phone navigation",
  );
}
