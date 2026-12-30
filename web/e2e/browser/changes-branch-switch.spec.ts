import { execFileSync } from "node:child_process";
import { getServerId } from "../support/helpers/server-id";
import { test, expect } from "../support/fixtures";
import {
  AFTER,
  cleanupTasks,
  createWorkspaceWithMountedTabDiff,
  openWorkspaceChanges,
} from "./changes-pane-helpers";

test.afterEach(async () => {
  for (const task of cleanupTasks.splice(0)) await task.run();
});

test("Changes preserves the workspace and tab across cancel and explicit stash then switch", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const workspace = await createWorkspaceWithMountedTabDiff({ includeUntrackedFile: true });
  const git = (...args: string[]) =>
    execFileSync("git", args, { cwd: workspace.repoPath, encoding: "utf8" });
  const original = git("symbolic-ref", "HEAD");
  const target = "fix/#123-login";
  git("branch", target);
  await openWorkspaceChanges(page, workspace);
  const route = page.url();
  const switcher = page.getByTestId("changes-branch-switcher").filter({ visible: true });
  const choose = async () => {
    await switcher.click();
    await page.getByText(target, { exact: true }).click();
    await expect(page.getByText("Uncommitted changes", { exact: true })).toBeVisible();
  };
  await choose();
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  expect(git("symbolic-ref", "HEAD")).toBe(original);
  expect(git("stash", "list")).toBe("");
  await choose();
  await page.getByRole("button", { name: "Stash & Switch" }).click();
  await expect(switcher).toContainText(target);
  expect(git("symbolic-ref", "HEAD").trim()).toBe("refs/heads/" + target);
  expect(git("show", "stash@{0}:src/use-mounted-tab-set.ts")).toBe(AFTER);
  expect(git("show", "stash@{0}^3:zz-untracked.txt").trim()).toBe("remove me");
  await expect(
    page.getByTestId("workspace-header-title").filter({ visible: true }).first(),
  ).toHaveText(target);
  await expect(
    page.getByTestId(`sidebar-workspace-row-${getServerId()}:${workspace.id}`),
  ).toContainText(target);
  expect(page.url()).toBe(route);
  await expect(page.getByTestId(/^workspace-working-diff-close-/)).toHaveCount(1);
});

test("a failed retry leaves the explicit stash available on the original branch", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const workspace = await createWorkspaceWithMountedTabDiff();
  const git = (...args: string[]) =>
    execFileSync("git", args, { cwd: workspace.repoPath, encoding: "utf8" });
  const original = git("symbolic-ref", "HEAD");
  git("branch", "vanishing-target");
  await openWorkspaceChanges(page, workspace);
  await page.getByTestId("changes-branch-switcher").filter({ visible: true }).click();
  await page.getByText("vanishing-target", { exact: true }).click();
  const confirm = page.getByRole("button", { name: "Stash & Switch" });
  await expect(confirm).toBeVisible();
  git("branch", "-d", "vanishing-target");
  await confirm.click();
  await expect(page.getByText(/Your changes are saved in the stash/).first()).toBeVisible();
  expect(git("symbolic-ref", "HEAD")).toBe(original);
  expect(git("show", "stash@{0}:src/use-mounted-tab-set.ts")).toBe(AFTER);
});
