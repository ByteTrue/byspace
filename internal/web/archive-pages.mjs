import { DatabaseSync } from "node:sqlite";
import path from "node:path";
import { randomUUID } from "node:crypto";
import assert from "node:assert/strict";
import { expect } from "@playwright/test";
const queries = new Map(),
  pages = [];
export function observe(socket, remote) {
  socket.onMessage((data) => {
    if (typeof data === "string" && data.includes("workspace.archive.list.request")) {
      const { message: m } = JSON.parse(data);
      if (m?.type === "workspace.archive.list.request") queries.set(m.requestId, m);
    }
    remote.send(data);
  });
  remote.onMessage((data) => {
    if (typeof data === "string" && data.includes("workspace.archive.list.response")) {
      const p = JSON.parse(data).message?.payload;
      const q = queries.get(p?.requestId);
      if (q && !q.workspaceId) {
        console.log("archive reply", q.query, q.limit, q.before, p.workspaces.length, p.hasMore);
        pages.push({ q, p });
      }
    }
    socket.send(data);
  });
}
export async function verify({ page, home, serverId, workspaceId, hostState, shots }) {
  const db = new DatabaseSync(path.join(home, "byspace.db"));
  try {
    db.exec("PRAGMA busy_timeout=5000");
    const get = (sql) => db.prepare(sql).all();
    assert.equal(get("SELECT id FROM workspaces").length, 1);
    assert.equal(get("SELECT id FROM agents").length, 0);
    const clone = db.prepare(
      "INSERT INTO workspaces(id,cwd,project,archived,seq,descriptor) SELECT ?,cwd,project,?,seq,json_set(descriptor,'$.id',?,'$.name','Twin notes') FROM workspaces WHERE id=? AND archived IS NOT NULL",
    );
    const add = db.prepare("INSERT INTO agents(id,workspace,seq,snapshot) VALUES(?,?,?,?)");
    const date = "2025-03-02T00:00:00.000Z";
    db.exec("BEGIN");
    db.prepare(
      "UPDATE workspaces SET archived=?, descriptor=json_set(descriptor,'$.name','Twin notes') WHERE id=? AND archived IS NOT NULL",
    ).run("2025-03-01T00:00:00.000Z", workspaceId);
    for (let i = 0; i < 250; i++) {
      const id = randomUUID(),
        agent = randomUUID();
      assert.equal(clone.run(id, date, id, workspaceId).changes, 1);
      add.run(
        agent,
        id,
        i + 1,
        JSON.stringify({
          id: agent,
          title: "Sibling " + i,
          provider: "codex",
          workspaceId: id,
          createdAt: date,
          updatedAt: date,
          background: false,
        }),
      );
    }
    db.exec("COMMIT");
    const ids = get("SELECT id FROM workspaces ORDER BY archived DESC,id DESC").map((w) => w.id);
    const snapshot = () => ({
      siblings: db.prepare("SELECT * FROM workspaces WHERE id<>? ORDER BY id").all(workspaceId),
      agents: get("SELECT * FROM agents ORDER BY id"),
      trees: get("SELECT * FROM managed_trees"),
      locations: get("SELECT id,cwd,project FROM workspaces ORDER BY id"),
    });
    const before = snapshot();
    await page.reload();
    await page.getByTestId("new-workspace-launch-trigger").first().waitFor();
    pages.length = 0;
    await page.keyboard.press("ControlOrMeta+k");
    const panel = page.getByTestId("command-center-panel");
    await panel.getByTestId("command-center-tab-archived").click();
    const row = (id) => panel.getByTestId("command-center-workspace-" + serverId + ":" + id);
    const target = row(workspaceId);
    const shot = async (name) => {
      if (shots) await page.screenshot({ path: path.join(shots, "pages-" + name + ".png") });
    };
    const first = panel
      .getByTestId(/^command-center-workspace-/)
      .filter({ visible: true })
      .first();
    for (const query of ["", "Twin notes"]) {
      if (query) {
        const input = panel.getByTestId("command-center-input");
        await input.fill("no-result-xyz");
        await expect(panel.getByTestId("command-center-empty")).toBeVisible();
        await input.fill(query);
      }
      await expect(first).toBeVisible({ timeout: 12000 });
      await shot(query ? "search-top" : "top");
      await first.hover();
      for (let i = 0; i < 26 && !(await target.isVisible()); i++) {
        await page.mouse.wheel(0, 2400);
        await page.waitForTimeout(140);
      }
      await shot(query ? "search-bottom" : "bottom");
      await expect(target).toBeVisible();
      await expect(target).toHaveCount(1);
      await expect(target).toContainText("Twin notes");
      await expect(target).not.toContainText("Sibling");
      const chain = pages.filter(({ q }) => (q.query ?? "") === query);
      assert.deepEqual(
        chain.map(({ p }) => p.workspaces.length),
        [200, 50, 1],
      );
      assert.deepEqual(
        chain.flatMap(({ p }) => p.workspaces.map((w) => w.workspaceId)),
        ids,
      );
      for (let i = 1; i < chain.length; i++) {
        const { archivedAt, workspaceId: id } = chain[i - 1].p.workspaces.at(-1);
        assert.deepEqual(chain[i].q.before, { archivedAt, workspaceId: id });
      }
      assert.equal(chain.at(-1).p.hasMore, false);
      assert.deepEqual(chain.at(-1).p.workspaces[0].agents, []);
    }
    await target.hover();
    await panel.getByTestId("command-center-unarchive-" + serverId + ":" + workspaceId).click();
    await expect.poll(hostState).toBe("active");
    await page.keyboard.press("Escape");
    await page.reload();
    const restored = page.getByTestId("sidebar-workspace-row-" + serverId + ":" + workspaceId);
    await expect(restored).toBeVisible({ timeout: 15000 });
    await restored.click();
    await expect(page.getByTestId("workspace-explorer-toggle").first()).toBeVisible();
    await expect(
      page.getByTestId("file-source-editor").locator(".cm-content").first(),
    ).toContainText("const after");
    await shot("restored");
    assert.deepEqual(snapshot(), before);
    assert.deepEqual(
      get("SELECT id FROM workspaces WHERE archived IS NULL").map((w) => w.id),
      [workspaceId],
    );
    console.log(
      "PASS #632 same-name archive pages exactly once, restored original empty workspace",
      serverId,
      workspaceId,
      "siblings, agents and checkouts unchanged",
    );
  } finally {
    db.close();
  }
}
