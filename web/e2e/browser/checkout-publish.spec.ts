import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { copyFile, mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, test as base } from "../support/fixtures";
import { gotoWorkspace } from "../support/helpers/launcher";
import {
  archiveWorkspaceFromDaemon,
  connectNewWorkspaceDaemonConnection,
  openProjectViaDaemon,
} from "../support/helpers/new-workspace";
import { createTempGitRepo } from "../support/helpers/workspace";
import { waitForWorkspaceTabsVisible } from "../support/helpers/workspace-tabs";

function isolatedGit(fixture: string): Record<string, string> {
  return {
    GIT_ALLOW_PROTOCOL: "file",
    GIT_CONFIG_NOSYSTEM: "1",
    GIT_CONFIG_GLOBAL: path.join(fixture, "gitconfig"),
    GIT_CONFIG_COUNT: "0",
    GIT_CONFIG_PARAMETERS: "",
  };
}

const test = base.extend<{}, { publishForgeDir: string }>({
  publishForgeDir: [
    async ({ e2eForkProviders }, provide) => {
      if (e2eForkProviders.length) throw new Error("Publish tests must use isolated providers");
      const fixture = await mkdtemp(path.join(tmpdir(), "byspace-publish-gh-"));
      try {
        const root = path.resolve(import.meta.dirname, "../../..");
        const suffix = process.platform === "win32" ? ".exe" : "";
        const cli = path.join(fixture, "gh" + suffix);
        const prebuilt = path.join(root, ".dev", "bin", "publish-fixture-gh" + suffix);
        if (existsSync(prebuilt)) {
          await copyFile(prebuilt, cli);
        } else {
          execFileSync("go", ["build", "-o", cli, "./internal/server/testdata/publish-gh"], {
            cwd: root,
            stdio: "pipe",
          });
        }
        await writeFile(path.join(fixture, "gitconfig"), "");
        await provide(fixture);
      } finally {
        await rm(fixture, { recursive: true, force: true });
      }
    },
    { scope: "worker" },
  ],
  e2eDaemonEnvironment: [
    async ({ publishForgeDir }, provide) => {
      await provide({
        PATH: publishForgeDir + path.delimiter + (process.env.PATH ?? ""),
        ...isolatedGit(publishForgeDir),
        BYSPACE_TEST_FORGE_CALLS: path.join(publishForgeDir, "calls.txt"),
        BYSPACE_TEST_FORGE_DEFAULT: "",
      });
    },
    { scope: "worker" },
  ],
});

test("publishes a fresh worktree and sends its selected base when creating a PR", async ({
  page,
  publishForgeDir,
}) => {
  test.setTimeout(120_000);

  function git(cwd: string, ...args: string[]): string {
    return execFileSync("git", args, {
      cwd,
      env: { ...process.env, ...isolatedGit(publishForgeDir) },
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    }).trim();
  }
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
    const origin = "https://github.com/byspace-test/fixture.git";
    git(repo.path, "remote", "add", "origin", origin);
    git(repo.path, "config", "url." + remote.replaceAll("\\", "/") + ".insteadOf", origin);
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

    await page.setViewportSize({ width: 1400, height: 900 });
    await gotoWorkspace(page, result.workspace.id);
    await waitForWorkspaceTabsVisible(page);

    const primary = page.getByTestId("changes-primary-cta").filter({ visible: true });
    await expect(primary).toHaveAccessibleName("Push");
    git(remote, "config", "receive.hideRefs", "refs/heads/" + branch);
    await primary.click();
    const rejection = page
      .getByTestId("app-toast-message")
      .filter({ hasText: "deny updating a hidden ref" });
    await expect(rejection).toBeVisible();
    expect(git(remote, "for-each-ref", "--format=%(refname)", "refs/heads/" + branch)).toBe("");
    expect(
      await readFile(path.join(publishForgeDir, "calls.txt"), "utf8").catch((error: unknown) => {
        if (error instanceof Error && "code" in error && error.code === "ENOENT") return "";
        throw error;
      }),
    ).toBe("");
    git(remote, "config", "--unset", "receive.hideRefs");
    await primary.click();
    await expect
      .poll(() => git(remote, "for-each-ref", "--format=%(refname)", "refs/heads/" + branch))
      .toBe("refs/heads/" + branch);
    await expect(primary).toHaveAccessibleName("Create PR");
    await primary.click();
    await expect(
      page.getByTestId("app-toast-message").filter({ hasText: "PR Created" }),
    ).toBeVisible({ timeout: 30_000 });
    const invocation = (await readFile(path.join(publishForgeDir, "calls.txt"), "utf8")).split(
      "\n",
    );
    expect(invocation).toEqual([
      "pr",
      "create",
      "--title",
      "topic change",
      "--body",
      "",
      "--repo",
      "github.com/byspace-test/fixture",
      "--head",
      branch,
      "--base",
      "release/next",
    ]);
  } finally {
    try {
      if (topic) await archiveWorkspaceFromDaemon(connection, topic);
    } finally {
      await connection.close().finally(repo.cleanup);
    }
  }
});
