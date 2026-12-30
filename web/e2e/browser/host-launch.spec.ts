import { buildHostWorkspaceRoute, buildHostRootRoute } from "@/utils/host-routes";
import { createMockIdleAgent } from "../support/helpers/archive-tab";
import { openCompactSettings } from "../support/helpers/settings";
import { connectSeedConnection, seedWorkspace } from "../support/helpers/seed-connection";
import { waitForConfirm } from "../support/helpers/confirm-dialog";
import { expect, test } from "../support/fixtures";
import { getE2EDaemonPort, wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { getServerId } from "../support/helpers/server-id";
import { seedVisitHosts } from "../support/helpers/settings-visit";
import {
  expectAddProjectTab,
  addProjectFlowHostTrigger,
} from "../support/helpers/add-project-flow";

test("a cold Host link keeps its offline destination through recovery and picker changes", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const remote = await startIsolatedHostDaemon("launch-b");
  try {
    let offline = true;
    await page.routeWebSocket(wsRoutePatternForPort(String(remote.port)), async (socket) => {
      if (offline) await socket.close();
      else socket.connectToServer();
    });
    await seedVisitHosts(page, remote);
    await page.goto(buildHostRootRoute(remote.serverId));
    const host = page.getByTestId("host-picker-trigger");
    await expect(page).toHaveURL(`/new?serverId=${remote.serverId}`);
    await expect(host).toContainText("Host B");
    await expect(host.locator(".bg-status-success")).toHaveCount(0);
    offline = false;
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await expect(host.locator(".bg-status-success")).toHaveCount(1, { timeout: 30000 });
    await page.setViewportSize({ width: 390, height: 844 });
    for (const id of [getServerId(), remote.serverId]) {
      await host.click();
      await page.getByTestId(`new-workspace-host-picker-option-${id}`).click();
      await expect(host).toContainText(id === remote.serverId ? "Host B" : "Host A");
    }
    const project = page.getByTestId("new-workspace-project-picker-trigger");
    await expect(project).toContainText("No project");
    await project.click();
    await page.getByTestId("new-workspace-project-picker-add-project").click();
    await expectAddProjectTab(page, "existing");
    await expect(addProjectFlowHostTrigger(page)).toContainText("Host B");
    await page.getByRole("button", { name: "Cancel", exact: true }).click();
    await page.getByRole("button", { name: "Open menu", exact: true }).click();
    await page.getByTestId("sidebar-global-new-workspace").click();
    await expect(page).toHaveURL(
      (url) => url.pathname === "/new" && url.searchParams.get("serverId") === remote.serverId,
    );
  } finally {
    await remote.close();
  }
});

test("dirty Back can be refused before accepting only the latest notification", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "dirty-back-" });
  try {
    const serverId = getServerId();
    const first = await createMockIdleAgent(workspace.connection, {
      cwd: workspace.repoPath,
      workspaceId: workspace.workspaceId,
      title: "First destination",
    });
    const last = await createMockIdleAgent(workspace.connection, {
      cwd: workspace.repoPath,
      workspaceId: workspace.workspaceId,
      title: "Last destination",
    });
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/open-project");
    await openCompactSettings(page, "/new");
    await page.getByTestId("settings-host-section-agent-profiles").click();
    await expect(page.getByTestId("agent-profiles-card")).toBeVisible();
    await page.setViewportSize({ width: 1440, height: 900 });
    const original = page.url();
    await page.getByTestId("agent-profiles-add-button").click();
    const name = page.getByTestId("agent-profile-name-input");
    await name.fill("Keep this draft");
    await page.evaluate(() => history.go(-2));
    await (await waitForConfirm(page, 10000)).dismiss();
    await expect(page).toHaveURL(original);
    await expect(name).toHaveValue("Keep this draft");
    await expect(page.getByTestId("confirm-dialog")).toHaveCount(0);
    const notify = async (ids: string[]) =>
      page.evaluate(
        (payload) => {
          for (const agentId of payload.ids)
            window.dispatchEvent(
              new CustomEvent("byspace:web-notification-click", {
                detail: { data: { serverId: payload.serverId, agentId } },
                cancelable: true,
              }),
            );
        },
        { serverId, ids },
      );
    await notify([first.id]);
    await (await waitForConfirm(page, 10000)).dismiss();
    await expect(page).toHaveURL(original);
    await expect(name).toHaveValue("Keep this draft");
    await expect(page.getByTestId("confirm-dialog")).toHaveCount(0);
    await notify([first.id, last.id]);
    await (await waitForConfirm(page, 10000)).accept();
    await expect(page).toHaveURL(buildHostWorkspaceRoute(serverId, workspace.workspaceId));
    await expect(page.getByTestId(`workspace-tab-agent_${last.id}`)).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await expect(page.getByTestId("confirm-dialog")).toHaveCount(0);
  } finally {
    await workspace.cleanup();
  }
});

test("a late Host A directory cannot occupy the same named Project on Host B", async ({ page }) => {
  const primary = await seedWorkspace({ repoPrefix: "late-host-" });
  const remote = await startIsolatedHostDaemon("late-host-b");
  const secondary = await connectSeedConnection({ port: remote.port });
  try {
    // Same path and name. Only Host A owns a Workspace on this branch.
    const { project } = await secondary.workspaceGit.addProject(primary.repoPath);
    expect(project?.projectDisplayName).toBe(primary.projectDisplayName);
    let release: (() => void) | undefined;
    await page.routeWebSocket(wsRoutePatternForPort(getE2EDaemonPort()), (socket) => {
      const server = socket.connectToServer();
      server.onMessage((message) => {
        if (String(message).includes('"workspace.list.response"') && !release) {
          release = () => socket.send(message);
        } else socket.send(message);
      });
    });
    await seedVisitHosts(page, remote);
    await page.goto(`/new?serverId=${getServerId()}`);
    await expect.poll(() => Boolean(release)).toBe(true);
    const host = page.getByTestId("host-picker-trigger");
    await host.click();
    await page.getByTestId(`new-workspace-host-picker-option-${remote.serverId}`).click();
    const isolation = page.getByTestId("workspace-create-isolation-trigger");
    await expect(isolation).toContainText("Project directory");
    release?.();
    await expect(
      page.getByTestId(`sidebar-workspace-row-${getServerId()}:${primary.workspaceId}`),
    ).toBeVisible();
    await expect(host).toContainText("Host B");
    await expect(page.getByTestId("new-workspace-project-picker-trigger")).toContainText(
      primary.projectDisplayName,
    );
    await expect(isolation).toContainText("Project directory");
  } finally {
    await secondary.close();
    await remote.close();
    await primary.cleanup();
  }
});
