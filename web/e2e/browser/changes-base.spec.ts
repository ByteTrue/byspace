import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test, expect } from "../support/fixtures";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { openWorkspaceChangesSurface } from "./changes-pane-helpers";

test("Changes retries a vanished comparison base and shows only commits after the selected remote tip", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const seed = await seedWorkspace({ repoPrefix: "changes-base-", repo: { branches: ["main"] } });
  let id: string | undefined;
  try {
    const { workspace, error } = await seed.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: seed.repoPath,
        projectId: seed.projectId,
        action: "branch-off",
        refName: "main",
        worktreeSlug: "base-picker",
        branchName: "base-picker",
      },
    });
    if (!workspace) throw new Error(String(error));
    id = workspace.id;
    const repoPath = workspace.workspaceDirectory;
    const git = (...args: string[]) =>
      execFileSync("git", args, { cwd: repoPath, encoding: "utf8" }).trim();
    const commit = (file: string) => {
      writeFileSync(path.join(repoPath, file), "committed\n");
      git("add", file);
      git("-c", "user.email=test@example.org", "-c", "user.name=Test", "commit", "-m", file);
    };
    git("update-ref", "refs/remotes/other/main", "HEAD");
    commit("first.txt");
    const ref = "refs/remotes/origin/main";
    git("update-ref", ref, "HEAD");
    commit("second.txt");
    const head = git("rev-parse", "HEAD");
    await openWorkspaceChangesSurface(page, { id, repoPath });
    const route = page.url();
    const picker = page.getByTestId("changes-base-picker").filter({ visible: true });
    const panel = page.getByTestId("working-diff-panel").filter({ visible: true });
    await expect(panel.getByTestId("diff-file-0")).toHaveAccessibleName(/first.txt/);
    await picker.click({ timeout: 10000 });
    const list = page.getByTestId("combobox-desktop-container");
    for (const branch of ["refs/heads/main", "refs/remotes/other/main", ref]) {
      await expect(list.getByText(branch, { exact: true })).toBeVisible();
    }
    await page.keyboard.press("Escape");
    await expect(list).toBeHidden();
    await picker.click();
    await expect(list.getByText(ref, { exact: true })).toBeVisible();
    git("update-ref", "-d", ref);
    await list.locator("input").fill("origin/main");
    await page.keyboard.press("Enter");
    await expect(list.getByRole("alert")).toBeVisible();
    await expect(panel.getByTestId("diff-file-0")).toHaveAccessibleName(/first.txt/);
    git("update-ref", ref, "HEAD~1");
    await list.getByRole("button", { name: "Retry" }).click();
    await expect(picker).toContainText("origin/main");
    await expect(panel.getByTestId("diff-file-0")).toHaveAccessibleName(/second.txt/);
    await expect(panel.getByTestId("diff-file-1")).toHaveCount(0);
    expect(page.url()).toBe(route);
    expect(git("rev-parse", "HEAD")).toBe(head);
    expect(git("symbolic-ref", "HEAD")).toBe("refs/heads/base-picker");
  } finally {
    if (id) await seed.connection.workspaceGit.archiveWorkspace(id).catch(() => undefined);
    await seed.cleanup();
  }
});

test("Changes shows the effective comparison after checking out an existing branch and reloading", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const seed = await seedWorkspace({
    repoPrefix: "changes-checkout-",
    repo: { branches: ["main", "topic"] },
  });
  let id: string | undefined;
  try {
    const { workspace, error } = await seed.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: seed.repoPath,
        projectId: seed.projectId,
        action: "checkout",
        refName: "topic",
      },
    });
    if (!workspace) throw new Error(String(error));
    id = workspace.id;
    const repoPath = workspace.workspaceDirectory;
    writeFileSync(path.join(repoPath, "topic.txt"), "topic work\n");
    execFileSync("git", ["add", "topic.txt"], { cwd: repoPath });
    execFileSync(
      "git",
      ["-c", "user.email=test@example.org", "-c", "user.name=Test", "commit", "-m", "topic work"],
      { cwd: repoPath },
    );
    await openWorkspaceChangesSurface(page, { id, repoPath });
    const picker = page.getByTestId("changes-base-picker").filter({ visible: true });
    await expect(picker).toContainText("Base: main");
    await page.reload();
    await expect(picker).toContainText("Base: main");
  } finally {
    if (id) await seed.connection.workspaceGit.archiveWorkspace(id).catch(() => undefined);
    await seed.cleanup();
  }
});
