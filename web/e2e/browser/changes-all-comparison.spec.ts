import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test, expect } from "../support/fixtures";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { diffHeaderForPath, openWorkspaceChangesSurface } from "./changes-pane-helpers";

test("Changes keeps a net comparison through base retargeting and recovers on a compact screen", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const seed = await seedWorkspace({ repoPrefix: "changes-net-", repo: { branches: ["main"] } });
  let id: string | undefined;
  try {
    const { workspace, error } = await seed.connection.workspaceGit.createWorkspace({
      source: {
        kind: "worktree",
        cwd: seed.repoPath,
        projectId: seed.projectId,
        action: "branch-off",
        refName: "main",
        worktreeSlug: "net-comparison",
        branchName: "net-comparison",
      },
    });
    if (!workspace) throw new Error(String(error));
    id = workspace.id;
    const repoPath = workspace.workspaceDirectory;
    const git = (...args: string[]) =>
      execFileSync("git", args, { cwd: repoPath, encoding: "utf8" }).trim();
    const write = (file: string, content: string) =>
      writeFileSync(path.join(repoPath, file), content);
    const commit = (message: string) => {
      git("add", ".");
      git("-c", "user.email=test@example.org", "-c", "user.name=Test", "commit", "-m", message);
    };

    write("net.txt", "base\n");
    write("spacing.txt", "a b\n");
    commit("comparison ancestor");
    const originalBase = git("rev-parse", "HEAD");
    git("update-ref", "refs/heads/net-base", originalBase);
    write("net.txt", "committed\n");
    write("committed-only.txt", "committed\n");
    commit("committed edits");
    const remoteBase = git("rev-parse", "HEAD");
    const exact = "refs/remotes/origin/net-base";
    git("update-ref", exact, remoteBase);
    write("net.txt", "working\n");
    write("untracked.txt", "working\n");
    write("spacing.txt", "a  b\n");
    const indexPath = git("rev-parse", "--path-format=absolute", "--git-path", "index");
    const index = readFileSync(indexPath);
    const headRef = git("symbolic-ref", "HEAD");

    let restoreOnRefresh = false;
    await page.routeWebSocket(daemonWsRoutePattern(), (browserSocket) => {
      const serverSocket = browserSocket.connectToServer();
      browserSocket.onMessage((message) => {
        if (restoreOnRefresh && typeof message === "string") {
          const frame = JSON.parse(message) as { message?: { type?: string } };
          if (frame.message?.type === "checkout.refresh.request") {
            restoreOnRefresh = false;
            git("update-ref", exact, remoteBase);
          }
        }
        serverSocket.send(message);
      });
    });
    await openWorkspaceChangesSurface(page, { id, repoPath });
    await page.setViewportSize({ width: 1440, height: 900 });
    const tree = page.getByTestId("changes-tree-panel").filter({ visible: true });
    const panel = page.getByTestId("working-diff-panel").filter({ visible: true });
    const mode = tree.getByTestId("changes-diff-status-trigger");
    await mode.click();
    await expect(page.getByTestId("changes-diff-mode-all")).toBeVisible();
    await page.getByTestId("changes-diff-mode-all").click();

    const picker = page.getByTestId("changes-base-picker").filter({ visible: true });
    const setBase = async (ref: string) => {
      await picker.click();
      await page.getByTestId("combobox-desktop-container").getByText(ref, { exact: true }).click();
      await expect(picker).toHaveAttribute("title", ref);
    };
    await setBase("refs/heads/net-base");
    await expect(diffHeaderForPath(panel, "net.txt")).toHaveAccessibleName("net.txt, +1, -1");
    await expect(diffHeaderForPath(panel, "committed-only.txt")).toBeVisible();
    await expect(diffHeaderForPath(panel, "untracked.txt")).toBeVisible();
    await expect(diffHeaderForPath(panel, "spacing.txt")).toBeVisible();
    const whitespace = panel.getByTestId("changes-toggle-whitespace");
    await whitespace.click();
    await expect(diffHeaderForPath(panel, "spacing.txt")).toHaveCount(0);
    await expect(diffHeaderForPath(panel, "net.txt")).toBeVisible();
    await whitespace.click();
    await expect(diffHeaderForPath(panel, "spacing.txt")).toBeVisible();

    await setBase(exact);
    await expect(mode).toContainText("All changes");
    await expect(diffHeaderForPath(panel, "committed-only.txt")).toHaveCount(0);
    await expect(diffHeaderForPath(panel, "net.txt")).toHaveAccessibleName("net.txt, +1, -1");
    await mode.click();
    await expect(page.getByTestId("changes-diff-mode-all")).toHaveAttribute("aria-checked", "true");
    await page.getByTestId("changes-diff-mode-committed").click();
    await expect(tree.getByText("No changes to display", { exact: true })).toBeVisible();
    await mode.click();
    await page.getByTestId("changes-diff-mode-all").click();

    await page.setViewportSize({ width: 390, height: 844 });
    const compactChanges = page.getByTestId("explorer-tab-changes").filter({ visible: true });
    if (!(await compactChanges.isVisible())) {
      await page.getByTestId("workspace-explorer-toggle").first().click();
    }
    await compactChanges.click();
    const compact = page.getByTestId("explorer-content-area").filter({ visible: true });
    const compactMode = compact.getByTestId("changes-diff-status-trigger");
    await expect(compactMode).toContainText("All changes");

    git("update-ref", "-d", exact);
    await expect(compact.getByRole("alert")).toContainText(/comparison base.*missing/i);
    await expect(compact.getByText("net.txt", { exact: true })).toHaveCount(0);
    await compactMode.click();
    await page.getByTestId("changes-diff-mode-uncommitted").click();
    await expect(compact.getByText("net.txt", { exact: true })).toBeVisible();
    await compactMode.click();
    await page.getByTestId("changes-diff-mode-all").click();
    await expect(compact.getByRole("alert")).toBeVisible();

    restoreOnRefresh = true;
    await compact.getByRole("button", { name: "Retry", exact: true }).click();
    await expect(compact.getByRole("alert")).toHaveCount(0);
    await expect(compact.getByText("net.txt", { exact: true })).toBeVisible();
    await expect(compact.getByText("committed-only.txt", { exact: true })).toHaveCount(0);
    await expect(compactMode).toContainText("All changes");
    expect(restoreOnRefresh).toBe(false);
    expect(readFileSync(indexPath)).toEqual(index);
    expect(git("rev-parse", "HEAD")).toBe(remoteBase);
    expect(git("symbolic-ref", "HEAD")).toBe(headRef);
  } finally {
    if (id) await seed.connection.workspaceGit.archiveWorkspace(id).catch(() => undefined);
    await seed.cleanup();
  }
});
