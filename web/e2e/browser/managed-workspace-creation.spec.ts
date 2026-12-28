import path from "node:path";
import { writeFile, unlink } from "node:fs/promises";
import { expect, test } from "../support/fixtures";
import { submitNewWorkspaceEmpty } from "../support/helpers/new-workspace";

test.use({ e2eWorkerIsolation: "managed-workspace-creation" });

test("keeps No project selected when the host cannot allocate a directory", async ({
  page,
  e2eWorkerConnection,
}) => {
  const home = process.env.E2E_BYSPACE_HOME;
  if (!home) throw new Error("Isolated worker home missing");
  await page.goto("/open-project");
  await page.getByTestId("open-project-no-project").click();
  const parent = path.join(home, "workspaces");
  await writeFile(parent, "occupied", { flag: "wx" });
  try {
    await submitNewWorkspaceEmpty(page);
    await expect(page.getByText(/managed workspace root/).first()).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Workspace project", exact: true }),
    ).toContainText("No project");
  } finally {
    await unlink(parent);
  }
  await submitNewWorkspaceEmpty(page);
  await expect(page).toHaveURL(/\/workspace\//);
  const { workspaceGit } = e2eWorkerConnection;
  const { entries } = await workspaceGit.fetchWorkspaces();
  const workspace = entries.find((entry) =>
    new URL(page.url()).pathname.endsWith("/workspace/" + entry.id),
  );
  if (!workspace) throw new Error("Missing created workspace");
  try {
    const row = page.getByTestId("sidebar-project-row-no-project");
    await expect(row.first()).toBeVisible();
    await page.reload();
    await expect(row.first()).toBeVisible();
  } finally {
    await page.close();
    expect((await workspaceGit.archiveWorkspace(workspace.id)).error).toBeNull();
  }
});
