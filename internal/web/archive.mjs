import { DatabaseSync } from "node:sqlite";
import { randomUUID } from "node:crypto";
import path from "node:path";
import { expect } from "@playwright/test";

// Only seed archived rows in the disposable workspace fixture. Never start a provider.
export async function checkArchive({ page, home, workspaceId, serverId, hostState, screenshots }) {
  const db = new DatabaseSync(path.join(home, "byspace.db"));
  const older = randomUUID();
  try {
    db.exec("PRAGMA busy_timeout=5000");
    const clone = db.prepare(
      "INSERT INTO workspaces(id,cwd,project,archived,seq,descriptor) SELECT ?,cwd,project,?,seq,json_set(descriptor,'$.id',?,'$.name',?) FROM workspaces WHERE id=? AND archived IS NOT NULL",
    );
    const date = "2025-01-01T00:00:00.000Z";
    expect(clone.run(older, date, older, "Quarterly ledger", workspaceId).changes).toBe(1);
    const add = db.prepare("INSERT INTO agents(id,workspace,seq,snapshot) VALUES(?,?,?,?)");
    for (const [index, title] of [
      "Invoices audit",
      "Receipts review",
      "Hidden payroll",
    ].entries()) {
      const id = randomUUID();
      add.run(
        id,
        older,
        index + 1,
        JSON.stringify({
          id,
          title,
          provider: "codex",
          workspaceId: older,
          createdAt: date,
          lastUserMessageAt: index === 0 ? null : "2025-02-01T00:00:00.000Z",
          updatedAt: index === 0 ? "2025-03-01T00:00:00.000Z" : date,
          background: index === 2,
        }),
      );
    }
    const { cwd } = db.prepare("SELECT cwd FROM workspaces WHERE id=?").get(workspaceId);
    for (const [i, title] of [
      "Garden design",
      "Orchard inventory",
      "Background note",
      "Nested note",
    ].entries()) {
      const id = randomUUID();
      add.run(
        id,
        workspaceId,
        4 + i,
        JSON.stringify({
          id,
          title,
          workspaceId,
          cwd,
          provider: "codex",
          model: null,
          thinkingOptionId: null,
          createdAt: date,
          updatedAt: date,
          archivedAt: new Date(Date.parse(date) + i * 60000).toISOString(),
          lastUserMessageAt: null,
          status: "idle",
          background: i === 2,
          labels: i === 3 ? { "paseo.parent-agent-id": "fixture" } : {},
          currentModeId: null,
          availableModes: [],
          pendingPermissions: [],
          persistence: null,
          capabilities: {
            supportsStreaming: true,
            supportsSessionPersistence: true,
            supportsDynamicModes: false,
            supportsMcpServers: false,
            supportsReasoningStream: false,
            supportsToolInvocations: false,
          },
        }),
      );
    }
  } finally {
    db.close();
  }
  await page.reload();
  await page.getByTestId("new-workspace-launch-trigger").first().waitFor();
  await page.keyboard.press("ControlOrMeta+k");
  const panel = page.getByTestId("command-center-panel");
  await panel.getByTestId("command-center-tab-archived").click();
  const input = panel.getByTestId("command-center-input");
  const rows = panel.locator('[data-testid^="command-center-workspace-' + serverId + ':"]');
  const capture = async (name) => {
    if (screenshots) await page.screenshot({ path: path.join(screenshots, "b6-" + name + ".png") });
  };
  await expect(rows).toHaveCount(2, { timeout: 12000 });
  await expect(rows.first()).toContainText("Draft workspace");
  await expect(rows.last()).toContainText("Quarterly ledger");
  await capture("recent");
  console.log("Archive rows", await rows.allTextContents());
  await input.fill("receipts");
  await expect(rows).toHaveCount(1);
  await expect(rows.last()).toContainText("Receipts review");
  await capture("receipts");
  await input.fill("audit ledger");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("Invoices audit");
  await capture("search");
  await input.fill("payroll");
  await expect(panel.getByTestId("command-center-empty")).toBeVisible();
  await input.fill("draft");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("Draft workspace");
  await rows.first().hover();
  await panel.getByTestId("command-center-unarchive-" + serverId + ":" + workspaceId).click();
  await page.keyboard.press("Escape");
  await page.getByTestId("sidebar-workspace-row-" + serverId + ":" + workspaceId).waitFor();
  await expect.poll(hostState).toBe("active");
  await capture("restore");
  await page.reload();
  await page.getByTestId("sidebar-workspace-row-" + serverId + ":" + workspaceId).click();
  await page.getByTestId("workspace-header-menu-trigger").filter({ visible: true }).first().click();
  await page
    .getByRole("menuitem", { name: /^Archived agents/ })
    .filter({ visible: true })
    .click();
  const menu = page.locator('[data-testid^="archived-agents-menu-agent-"]:visible');
  await expect(menu).toHaveCount(2, { timeout: 10000 });
  await expect(menu.first()).toContainText("Orchard inventory");
  await expect(menu.last()).toContainText("Garden design");
  await capture("menu");
  await page.keyboard.press("Escape");
  await page.keyboard.press("ControlOrMeta+k");
  await panel.getByTestId("command-center-tab-archived").click();
  await input.fill("invnetory");
  const history = panel.locator('[data-testid^="command-center-archived-agent-"]');
  await expect(history).toHaveCount(1);
  await expect(history.first()).toContainText("Orchard inventory");
  await capture("history");
  await input.fill("draft");
  await expect(panel.getByTestId("command-center-empty")).toBeVisible();
  await page.keyboard.press("Escape");
  console.log(
    "PASS restored workspace menu, archive dates, child and background exclusions, scoped typo search and Escape",
  );
  console.log(
    "PASS archive ordering, title lookup, cross-field search, background exclusion and restore",
  );
}
