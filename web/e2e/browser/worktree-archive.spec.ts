import { existsSync } from "node:fs";
import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  archiveWorkspaceFromDaemon,
  connectNewWorkspaceDaemonConnection,
  createWorktreeViaDaemon,
  openProjectViaDaemon,
} from "../support/helpers/new-workspace";
import { getServerId } from "../support/helpers/server-id";
import {
  archiveWorkspaceFromSidebar,
  expectWorkspaceAbsentFromSidebar,
} from "../support/helpers/sidebar";
import { createTempGitRepo } from "../support/helpers/workspace";
import {
  waitForSidebarHydration,
  waitForWorkspaceInSidebar,
} from "../support/helpers/workspace-ui";

test.describe("Workspace archive with worktree backing", () => {
  let connection: Awaited<ReturnType<typeof connectNewWorkspaceDaemonConnection>>;
  let tempRepo: { path: string; cleanup: () => Promise<void> };
  const createdWorktreeDirectories = new Set<string>();

  test.describe.configure({ retries: 1, timeout: 120_000 });

  test.beforeEach(async () => {
    connection = await connectNewWorkspaceDaemonConnection();
    tempRepo = await createTempGitRepo("wt-archive-");
  });

  test.afterEach(async () => {
    for (const directory of createdWorktreeDirectories) {
      await archiveWorkspaceFromDaemon(connection, directory).catch(() => undefined);
    }
    createdWorktreeDirectories.clear();
    await connection?.close().catch(() => undefined);
    await tempRepo?.cleanup().catch(() => undefined);
  });

  test("a managed worktree rejects duplicate directory registration and deletes when its workspace is archived", async ({
    page,
  }) => {
    const serverId = getServerId();
    await openProjectViaDaemon(connection, tempRepo.path);
    const first = await createWorktreeViaDaemon(connection, {
      cwd: tempRepo.path,
      slug: `shared-archive-${Date.now()}`,
    });
    createdWorktreeDirectories.add(first.workspaceDirectory);

    const duplicatePayload = await connection.workspaceGit.createWorkspace({
      source: {
        kind: "directory",
        path: first.workspaceDirectory,
      },
    });
    expect(duplicatePayload.workspace).toBeNull();
    expect(duplicatePayload.errorCode).toBe("workspace_already_exists");
    expect(duplicatePayload.existingWorkspaceId).toBe(first.workspaceId);

    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await waitForWorkspaceInSidebar(page, { serverId, workspaceId: first.workspaceId });

    await archiveWorkspaceFromSidebar(page, first.workspaceId);

    await expectWorkspaceAbsentFromSidebar(page, first.workspaceId);
    await expect.poll(() => existsSync(first.workspaceDirectory), { timeout: 30_000 }).toBe(false);
    createdWorktreeDirectories.delete(first.workspaceDirectory);
  });
});
