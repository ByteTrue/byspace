import { expect, test } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";

test("accepted terminal creation survives widening while the tabs sheet closes", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const gate = await installDaemonWebSocketGate(page);
  const session = await seedMockAgentWorkspace({
    repoPrefix: "compact-resize-action-",
    title: "Resize test",
  });
  try {
    await openAgentRoute(page, session);
    await page.getByTestId("workspace-tab-switcher-trigger").click();
    const sheet = page.getByRole("dialog", { name: "Workspace tabs", exact: true });
    await expect(sheet).toBeVisible();
    gate.holdNextConnectionRequest("create_terminal_request");
    await sheet.getByRole("button", { name: "New terminal", exact: true }).click();
    await page.setViewportSize({ width: 1000, height: 844 });
    await gate.waitForHeldConnectionRequest();
    gate.releaseHeldConnectionRequest();
    await expect(page.locator('[data-testid="terminal-surface"]:visible')).toHaveCount(1);
  } finally {
    const terminals = await session.connection.terminal.listTerminals(session.cwd, undefined, {
      workspaceId: session.workspaceId,
    });
    for (const terminal of terminals.terminals)
      await session.connection.terminal.killTerminal(terminal.id);
    await session.cleanup();
  }
});
