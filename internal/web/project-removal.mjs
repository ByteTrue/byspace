import { expect } from "@playwright/test";
import { readFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import path from "node:path";

export async function checkRemoval({ page, click, cli, root, home, entry, trees }) {
  const shot = async (name) => {
    if (process.env.BYSPACE_TEST_SHOTS)
      await page.screenshot({
        path: path.join(process.env.BYSPACE_TEST_SHOTS, "remove-" + name + ".png"),
      });
  };
  const project = page
    .getByTestId(/^sidebar-project-row-/)
    .filter({ visible: true })
    .first();
  const original = cli("project", "ls").projects[0];
  expect(original.projectRootPath).toBe(root);
  const preserved = () => {
    expect(readFileSync(path.join(root, "audit.ts"), "utf8")).toBe("const before = true;\n");
    if (trees) {
      expect(readFileSync(path.join(entry.workspaceDirectory, "audit.ts"), "utf8")).toBe(
        "const before = true;\n",
      );
      expect(cli("worktree", "ls", "--cwd", root).worktrees.map((w) => w.worktreePath)).toEqual(
        trees.map((w) => w.worktreePath),
      );
    }
  };
  const unchanged = () => {
    preserved();
    expect(cli("project", "ls").projects.map((p) => p.projectId)).toEqual([original.projectId]);
    expect(cli("workspace", "ls").entries.map((w) => w.id)).toEqual(entry ? [entry.id] : []);
  };
  const localKind = entry ? "local" : "empty";
  const kind = trees ? "worktree" : localKind;
  const open = async () => {
    await project.click({ button: "right" });
    await click(/^sidebar-project-menu-remove-/);
  };
  const confirm = async (accept) => {
    const event = page.waitForEvent("dialog", { timeout: 8000 }).then(async (d) => {
      const msg = d.message();
      console.log(kind, d.type(), accept, msg);
      if (accept && d.type() === "confirm" && msg.includes("ExampleProject")) await d.accept();
      else await d.dismiss();
      return msg;
    });
    await open();
    return await event;
  };
  await expect(project).toBeVisible();
  unchanged();
  await shot(kind + "-before");
  if (trees) {
    let prompted = false;
    page.once("dialog", async (d) => {
      prompted = true;
      await d.dismiss();
    });
    await open();
    const notice = page
      .getByText(/Archive the linked worktree .* separately before removing this project/)
      .first();
    await expect(notice).toBeVisible();
    await expect(notice).toContainText(entry.name);
    expect(prompted).toBe(false);
    await shot(kind + "-blocked");
    await page.reload();
    await expect(project).toBeVisible();
    unchanged();
    console.log(
      "PASS linked worktree identified before confirmation, project, workspace, checkout and files retained",
    );
    return;
  }
  const preview = await confirm(false);
  expect(preview).toContain("Files on disk will not be changed.");
  if (entry) expect(preview).toContain("archive 1 workspace");
  expect(preview).toContain("Remove project?");
  unchanged();
  await shot(kind + "-cancel");
  expect(await confirm(true)).toBe(preview);
  await expect.poll(() => cli("project", "ls").projects.length).toBe(0);
  await expect(project).toBeHidden();
  await page.reload();
  await page.getByTestId("sidebar-add-project").first().waitFor();
  await expect(project).toBeHidden();
  expect(cli("workspace", "ls").entries).toEqual([]);
  const db = new DatabaseSync(path.join(home, "byspace.db"), { readOnly: true });
  try {
    const archived = db.prepare("SELECT id,project,archived FROM workspaces").all();
    expect(archived.length).toBe(entry ? 1 : 0);
    if (entry) {
      expect(archived[0].id).toBe(entry.id);
      expect(archived[0].archived).toBeTruthy();
      expect(archived[0].project).toBeNull();
    }
  } finally {
    db.close();
  }
  preserved();
  await shot(kind + "-removed");
  console.log("PASS", kind, "cancel, confirm, reload, exact archive count, file retained");
}
