import { execFileSync } from "node:child_process";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { gotoWorkspace } from "../support/helpers/launcher";
import {
  archiveWorkspaceFromDaemon,
  connectNewWorkspaceDaemonConnection,
  openProjectViaDaemon,
} from "../support/helpers/new-workspace";
import { createTempGitRepo } from "../support/helpers/workspace";
import { waitForWorkspaceTabsVisible } from "../support/helpers/workspace-tabs";

function git(cwd: string, ...args: string[]): string {
  return execFileSync("git", args, {
    cwd,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  }).trim();
}

test("publishes a fresh worktree and sends its selected base when creating a PR", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const repo = await createTempGitRepo("publish-");
  const connection = await connectNewWorkspaceDaemonConnection().catch(async (error: unknown) => {
    await repo.cleanup();
    throw error;
  });
  let topic: string | undefined;
  try {
    const remote = path.join(repo.path, ".git", "fixture.git");
    await mkdir(remote);
    git(remote, "init", "--bare", "-b", "main");
    git(repo.path, "remote", "add", "origin", remote);
    git(repo.path, "config", "push.autoSetupRemote", "false");
    git(repo.path, "config", "branch.autoSetupMerge", "always");
    git(repo.path, "branch", "release/next");
    git(repo.path, "push", "origin", "refs/heads/main", "refs/heads/release/next");
    await openProjectViaDaemon(connection, repo.path);
    const result = await connection.workspaceGit.createBySpaceWorktree({
      cwd: repo.path,
      worktreeSlug: "publish",
      refName: "origin/release/next",
    });
    expect(result.error).toBeFalsy();
    if (!result.workspace) throw new Error("Creation did not return a workspace");
    topic = result.workspace.workspaceDirectory;
    const branch = git(topic, "symbolic-ref", "--short", "HEAD");
    await writeFile(path.join(topic, "topic.txt"), "topic change");
    git(topic, "add", "topic.txt");
    git(topic, "commit", "-m", "topic change");
    expect(git(topic, "for-each-ref", "--format=%(upstream)", "refs/heads/" + branch)).toBe("");

    // The browser uses the real daemon for checkout and Push. Stub only the
    // forge-facing replies here. Server integration tests verify real PR RPC
    // handling and the command sent to the forge.
    let requested: string | undefined;
    await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
      const server = browser.connectToServer();
      browser.onMessage((message) => {
        const frame = typeof message === "string" ? JSON.parse(message) : null;
        const request = frame?.message;
        if (
          request?.type === "checkout.pr.get_status.request" ||
          request?.type === "checkout.pr.create.request"
        ) {
          const isCreate = request.type === "checkout.pr.create.request";
          if (isCreate) requested = request.baseRef;
          browser.send(
            JSON.stringify({
              type: "session",
              message: {
                type: isCreate ? "checkout.pr.create.response" : "checkout.pr.get_status.response",
                payload: {
                  cwd: request.cwd,
                  requestId: request.requestId,
                  error: null,
                  ...(isCreate
                    ? { url: "https://github.com/byspace-test/fixture/pull/42", number: 42 }
                    : { status: null, authState: "authenticated", forge: "github" }),
                },
              },
            }),
          );
          return;
        }
        server.send(message);
      });
      server.onMessage((message) => browser.send(message));
    });
    await page.setViewportSize({ width: 1400, height: 900 });
    await gotoWorkspace(page, result.workspace.id);
    await waitForWorkspaceTabsVisible(page);

    const primary = page.getByTestId("changes-primary-cta").filter({ visible: true });
    await expect(primary).toHaveAccessibleName("Push");
    await primary.click();
    await expect
      .poll(() => git(remote, "for-each-ref", "--format=%(refname)", "refs/heads/" + branch))
      .toBe("refs/heads/" + branch);
    await expect(primary).toHaveAccessibleName("Create PR");
    await primary.click();
    await expect
      .poll(() => requested)
      .toMatch(/^(refs\/remotes\/origin\/|origin\/|refs\/heads\/)?release\/next$/);
    await expect(
      page.getByTestId("app-toast-message").filter({ hasText: "PR Created" }),
    ).toBeVisible();
  } finally {
    try {
      if (topic) await archiveWorkspaceFromDaemon(connection, topic);
    } finally {
      await connection.close().finally(repo.cleanup);
    }
  }
});
