import { execFileSync } from "node:child_process";
import { unlink, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { gotoWorkspace } from "../support/helpers/launcher";
import {
  archiveWorkspaceFromDaemon,
  connectNewWorkspaceDaemonConnection,
  createWorktreeViaDaemon,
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

test("local merge reports a dirty base and advances it after the user retries", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const repo = await createTempGitRepo("local-merge-");
  const connection = await connectNewWorkspaceDaemonConnection();
  let topic: string | undefined;
  try {
    await openProjectViaDaemon(connection, repo.path);
    const workspace = await createWorktreeViaDaemon(connection, {
      cwd: repo.path,
      slug: "local-merge",
    });
    topic = workspace.workspaceDirectory;
    await writeFile(path.join(topic, "topic.txt"), "topic change");
    git(topic, "add", "--", "topic.txt");
    git(
      topic,
      "-c",
      "user.name=Fixture",
      "-c",
      "user.email=fixture@example.test",
      "commit",
      "-m",
      "topic change",
    );
    const topicHead = git(topic, "rev-parse", "HEAD");
    const originalBase = git(repo.path, "rev-parse", "HEAD");
    const untracked = path.join(repo.path, "keep-local.txt");
    await writeFile(untracked, "local work");
    await connection.workspaceGit.checkoutRefresh(topic);

    const replies: Array<{ success: boolean; error: unknown }> = [];
    page.on("websocket", (socket) => {
      socket.on("framereceived", ({ payload }) => {
        const frame = JSON.parse(payload.toString()) as {
          message?: { type: string; payload: { success: boolean; error: unknown } };
        };
        if (frame.message?.type === "checkout.merge.response") replies.push(frame.message.payload);
      });
    });
    await page.setViewportSize({ width: 1400, height: 900 });
    await gotoWorkspace(page, workspace.workspaceId);
    await waitForWorkspaceTabsVisible(page);
    const primary = page.getByTestId("changes-primary-cta").filter({ visible: true });
    await expect(primary).toHaveAccessibleName("Merge locally");
    await primary.click();
    await expect(page.getByText(/target has uncommitted changes/i).last()).toBeVisible();
    await expect(primary).toHaveAccessibleName("Merge locally");
    expect(git(repo.path, "rev-parse", "HEAD")).toBe(originalBase);

    await unlink(untracked);
    expect(git(repo.path, "status", "--porcelain", "--untracked-files=all")).toBe("");
    await primary.click();
    await expect.poll(() => replies.length, { timeout: 30_000 }).toBeGreaterThanOrEqual(2);
    expect(replies[1]).toMatchObject({ success: true, error: null });
    expect(git(repo.path, "rev-parse", "HEAD")).toBe(topicHead);
    expect(git(topic, "rev-parse", "HEAD")).toBe(topicHead);
    await expect(primary).toHaveAccessibleName("Archive workspace");
  } finally {
    try {
      if (topic) await archiveWorkspaceFromDaemon(connection, topic);
    } finally {
      await connection.close();
      await repo.cleanup();
    }
  }
});
