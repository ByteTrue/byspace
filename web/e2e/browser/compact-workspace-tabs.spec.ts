import { test, expect, type Page } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { renameModalInput, renameModalSubmit } from "../support/helpers/rename";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";

async function openTabs(page: Page) {
  await page.getByTestId("workspace-tab-switcher-trigger").click();
  const sheet = page.getByRole("dialog", { name: "Workspace tabs", exact: true });
  await expect(sheet).toBeVisible();
  await sheet.evaluate(async (element) => {
    await Promise.all(element.getAnimations().map((animation) => animation.finished));
  });
  return sheet;
}

for (const width of [320, 390]) {
  test(`compact workspace tabs select and create from a fixed footer at ${width}px`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width, height: 844 });
    const gate = await installDaemonWebSocketGate(page);
    const title = "Compact workspace agent with a long title";
    const session = await seedMockAgentWorkspace({ repoPrefix: "compact-tabs-", title });
    try {
      await openAgentRoute(page, session);
      const trigger = page.getByTestId("workspace-tab-switcher-trigger");
      await expect(trigger).toHaveText("1");
      await expect(page.getByTestId("workspace-tabs-row")).toHaveCount(0);
      const explorer = page.getByTestId("workspace-explorer-toggle").filter({ visible: true });
      const actions = page.getByTestId("workspace-header-menu-trigger");
      const triggerBox = await trigger.boundingBox();
      for (const control of [actions, explorer]) {
        await expect(control).toBeVisible();
        const box = await control.boundingBox();
        expect(box).not.toBeNull();
        expect(box!.x).toBeGreaterThanOrEqual(0);
        expect(box!.x + box!.width).toBeLessThanOrEqual(width);
        expect(
          Math.abs(box!.y + box!.height / 2 - triggerBox!.y - triggerBox!.height / 2),
        ).toBeLessThan(8);
      }

      let sheet = await openTabs(page);
      const list = sheet.getByRole("list", { name: "Workspace tabs" });
      await expect(list.getByRole("listitem")).toHaveCount(1);
      await expect(list.getByRole("button", { name: title, exact: true })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      await sheet.getByRole("button", { name: "New agent", exact: true }).click();
      await expect(sheet).toHaveCount(0);
      await expect(trigger).toHaveText("2");
      await expect(page.getByTestId("message-input-root").filter({ visible: true })).toHaveCount(1);

      for (let count = 3; count <= 22; count += 1) {
        sheet = await openTabs(page);
        await sheet.getByRole("button", { name: "New agent", exact: true }).click();
        await expect(sheet).toHaveCount(0);
        await expect(trigger).toHaveText(String(count));
      }
      sheet = await openTabs(page);
      await expect(list.getByRole("listitem")).toHaveCount(22);
      const newAgent = sheet.getByRole("button", { name: "New agent", exact: true });
      const newTerminal = sheet.getByRole("button", { name: "New terminal", exact: true });
      await expect(newTerminal).toBeInViewport();
      const footerBefore = await newTerminal.boundingBox();
      await list.getByRole("listitem").last().scrollIntoViewIfNeeded();
      await expect.poll(() => list.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
      const footerAfter = await newTerminal.boundingBox();
      expect(footerAfter!.y).toBeCloseTo(footerBefore!.y, 0);
      await expect(newAgent).toBeInViewport();
      await expect(newTerminal).toBeInViewport();
      const listBox = await list.boundingBox();
      expect(listBox!.y + listBox!.height).toBeLessThanOrEqual(footerAfter!.y);
      await page.screenshot({ path: testInfo.outputPath("workspace-tabs.png") });

      await list.getByRole("button", { name: title, exact: true }).click();
      await expect(sheet).toHaveCount(0);
      await expect(page).toHaveTitle(title);
      sheet = await openTabs(page);
      await expect(list.getByRole("button", { name: title, exact: true })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      await sheet.getByRole("button", { name: "Close", exact: true }).click();
      await expect(sheet).toHaveCount(0);
      sheet = await openTabs(page);
      // Tap the backdrop over the real Explorer control; that tap must only dismiss the sheet.
      const explorerBox = await explorer.boundingBox();
      await page.mouse.click(
        explorerBox!.x + explorerBox!.width / 2,
        explorerBox!.y + explorerBox!.height / 2,
      );
      await expect(sheet).toHaveCount(0);
      await expect(explorer).toHaveAttribute("aria-expanded", "false");
      await expect(page).toHaveTitle(title);
      sheet = await openTabs(page);
      gate.holdNextConnectionRequest("terminal.create.request");
      await newTerminal.click();
      await expect(sheet).toHaveCount(0);
      await gate.waitForHeldConnectionRequest();
      sheet = await openTabs(page);
      await expect(newTerminal).toBeDisabled();
      await expect(newAgent).toBeEnabled();
      await sheet.getByRole("button", { name: "Close", exact: true }).click();
      await expect(sheet).toHaveCount(0);
      gate.releaseHeldConnectionRequest();
      await expect(trigger).toHaveText("23");
      await expect(
        page.locator('[data-testid="terminal-surface"]').filter({ visible: true }).first(),
      ).toBeVisible({ timeout: 30_000 });
    } finally {
      const terminals = await session.connection.terminal.listTerminals(session.cwd, undefined, {
        workspaceId: session.workspaceId,
      });
      for (const terminal of terminals.terminals) {
        await session.connection.terminal.killTerminal(terminal.id);
      }
      await session.cleanup();
    }
  });

  test(`compact workspace tab actions preserve selection at ${width}px`, async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width, height: 844 });
    const firstTitle = "Inactive agent";
    const activeTitle = "Selected agent";
    const session = await seedMockAgentWorkspace({
      repoPrefix: "compact-tab-actions-",
      title: firstTitle,
    });
    try {
      await openAgentRoute(page, session);
      const second = await session.connection.agent.createAgent({
        provider: "mock",
        cwd: session.cwd,
        workspaceId: session.workspaceId,
        title: activeTitle,
        modeId: "load-test",
        model: "ten-second-stream",
      });
      await openAgentRoute(page, { agentId: second.id, workspaceId: session.workspaceId });
      let sheet = await openTabs(page);
      const list = sheet.getByRole("list", { name: "Workspace tabs" });
      await expect(list.getByRole("button", { name: activeTitle, exact: true })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      const menuBase = `workspace-tab-menu-agent_${session.agentId}`;
      await list.getByRole("button", { name: `Open menu for ${firstTitle}`, exact: true }).click();
      await expect(page.getByTestId(`${menuBase}-rename`)).toBeVisible();
      await expect(page).toHaveTitle(activeTitle);
      await page.getByTestId(`${menuBase}-rename`).click();
      const modalPrefix = `workspace-tab-rename-modal-agent-${session.agentId}`;
      const input = renameModalInput(page, modalPrefix);
      await expect(input).toHaveValue(firstTitle);
      await input.fill("Renamed inactive agent");
      await renameModalSubmit(page, modalPrefix).click();
      await expect(input).toHaveCount(0);
      await expect(
        list.getByRole("button", { name: "Renamed inactive agent", exact: true }),
      ).toHaveAttribute("aria-pressed", "false");
      await expect(page).toHaveTitle(activeTitle);
      await sheet.getByRole("button", { name: "New agent", exact: true }).click();
      await expect(sheet).toHaveCount(0);
      await expect(page.getByTestId("workspace-tab-switcher-trigger")).toHaveText("3");
      sheet = await openTabs(page);
      await list.getByRole("button", { name: activeTitle, exact: true }).click();
      await expect(sheet).toHaveCount(0);
      await expect(page).toHaveTitle(activeTitle);
      sheet = await openTabs(page);
      const draftMenu = list.getByRole("button", { name: "Open menu for New Agent", exact: true });
      await expect(draftMenu).toBeVisible();
      await draftMenu.click();
      await page.getByRole("menuitem", { name: "Close", exact: true }).click();
      await expect(page.getByRole("menu")).toHaveCount(0);
      await expect(sheet).toBeVisible();
      await expect(list.getByRole("listitem")).toHaveCount(2);
      await expect(page.getByTestId("workspace-tab-switcher-trigger")).toHaveText("2");
      await expect(list.getByRole("button", { name: activeTitle, exact: true })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      await expect(page).toHaveTitle(activeTitle);
    } finally {
      await session.cleanup();
    }
  });
}
