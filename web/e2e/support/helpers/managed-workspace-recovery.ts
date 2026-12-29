import { mkdir, readFile, readdir, rmdir, unlink, writeFile } from "node:fs/promises";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { expect, test } from "../fixtures";
import { submitNewWorkspaceEmpty } from "./new-workspace";
import { getServerId } from "./server-id";

import type { Page } from "@playwright/test";
import type { SeedDaemonConnection } from "./seed-connection";

export async function expectManagedWorkspaceRecovery(page: Page, connection: SeedDaemonConnection) {
  const { workspaceGit } = connection;
  await page.goto("/open-project");
  await page.getByTestId("open-project-no-project").click();
  await submitNewWorkspaceEmpty(page);
  await expect(page).toHaveURL(/\/workspace\//);
  const { entries } = await workspaceGit.fetchWorkspaces();
  const route = new URL(page.url()).pathname;
  const workspace = entries.find((entry) => route.endsWith("/workspace/" + entry.id));
  if (!workspace) throw new Error(`Missing managed workspace for ${route}`);
  const { id, workspaceDirectory } = workspace;
  const agent = await connection.agent.createAgent({
    provider: "mock",
    cwd: workspaceDirectory,
    workspaceId: id,
    title: "Recovery",
  });
  expect((await workspaceGit.archiveWorkspace(id)).error).toBeNull();
  await page.goto(`${buildHostWorkspaceRoute(getServerId(), id)}?open=agent%3A${agent.id}`);
  const action = page.getByTestId("workspace-recovery-action");
  await expect(action).toHaveText("Unarchive");
  await rmdir(workspaceDirectory);
  await action.click();
  await expect(action).toHaveText("Restore");
  await expect(readdir(workspaceDirectory)).rejects.toMatchObject({ code: "ENOENT" });
  await expect(page.getByText(/Deleted files cannot be recovered/)).toBeVisible();
  await mkdir(workspaceDirectory);
  await action.click();
  await expect(action).toHaveText("Unarchive");
  const changed = page.getByTestId("workspace-recovery-error");
  await expect(changed).toContainText("workspace directory changed");
  await rmdir(workspaceDirectory);
  await action.click();
  await expect(action).toHaveText("Restore");
  await expect(changed).toContainText("workspace directory changed");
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
}
