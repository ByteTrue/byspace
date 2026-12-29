import { readFile, readdir, rmdir, unlink, writeFile } from "node:fs/promises";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { expect, test } from "../support/fixtures";
import { submitNewWorkspaceEmpty } from "../support/helpers/new-workspace";
import { getServerId } from "../support/helpers/server-id";

test.use({ e2eWorkerIsolation: "managed-workspace-recovery" });

for (const viewport of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
]) {
  test(`restore a missing No project workspace at ${viewport.width}px`, async ({
    page,
    e2eWorkerConnection,
  }) => {
    await page.setViewportSize(viewport);
    const { workspaceGit } = e2eWorkerConnection;
    await page.goto("/open-project");
    await page.getByTestId("open-project-no-project").click();
    await submitNewWorkspaceEmpty(page);
    await expect(page).toHaveURL(/\/workspace\//);
    const { entries } = await workspaceGit.fetchWorkspaces();
    const route = new URL(page.url()).pathname;
    const workspace = entries.find((entry) => route.endsWith("/workspace/" + entry.id));
    if (!workspace) throw new Error(`Missing managed workspace for ${route}`);
    const { id, workspaceDirectory } = workspace;
    const agent = await e2eWorkerConnection.agent.createAgent({
      provider: "mock",
      cwd: workspaceDirectory,
      workspaceId: id,
      title: "Recovery",
    });
    expect((await workspaceGit.archiveWorkspace(id)).error).toBeNull();
    await rmdir(workspaceDirectory);
    await page.goto(`${buildHostWorkspaceRoute(getServerId(), id)}?open=agent%3A${agent.id}`);
    const action = page.getByTestId("workspace-recovery-action");
    await expect(action).toHaveText("Restore");
    await expect(page.getByText(/Deleted files cannot be recovered/)).toBeVisible();
    const path = test.info().outputPath("empty-workspace.png");
    await page.screenshot({ path });
    await test.info().attach("Empty workspace warning", {
      path,
      contentType: "image/png",
    });
    await writeFile(workspaceDirectory, "occupied", { flag: "wx" });
    await action.click();
    await expect(action).toHaveText("Retry");
    await expect(page.getByText(/managed workspace path is occupied/)).toBeVisible();
    expect(await readFile(workspaceDirectory, "utf8")).toBe("occupied");
    await unlink(workspaceDirectory);
    await action.click();
    await expect(action).toBeHidden();
    await expect
      .poll(async () => (await workspaceGit.fetchWorkspaces()).entries.map((ws) => ws.id))
      .toContain(id);
    expect(await readdir(workspaceDirectory)).toEqual([]);
    await page.close();
    expect((await workspaceGit.archiveWorkspace(id)).error).toBeNull();
  });
}
