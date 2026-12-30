import { buildHostWorkspaceRoute, buildHostRootRoute } from "@/utils/host-routes";
import { createMockIdleAgent } from "../support/helpers/archive-tab";
import { openCompactSettings } from "../support/helpers/settings";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { waitForConfirm } from "../support/helpers/confirm-dialog";
import { expect, test } from "../support/fixtures";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { getServerId } from "../support/helpers/server-id";
import { seedVisitHosts } from "../support/helpers/settings-visit";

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
    const heading = page.getByRole("heading", { name: "Projects on Host B" });
    await expect(heading).toBeVisible();
    const add = page.getByTestId("open-project-submit");
    await expect(add).toBeDisabled();
    offline = false;
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await expect(add).toBeEnabled({ timeout: 30000 });
    await page.setViewportSize({ width: 390, height: 844 });
    for (const id of [getServerId(), remote.serverId]) {
      await page.getByRole("button", { name: "Switch host" }).click();
      await page.getByTestId(`host-chooser-row-${id}`).click();
      await expect(
        page.getByRole("heading", {
          name: id === remote.serverId ? "Projects on Host B" : "Projects on Host A",
        }),
      ).toBeVisible();
    }
    await page.getByTestId("open-project-no-project").click();
    await expect(page).toHaveURL(
      (url) => url.pathname === "/new" && url.searchParams.get("serverId") === remote.serverId,
    );
    await page.goBack();
    await expect(heading).toBeVisible();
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
    await openCompactSettings(page, "/open-project");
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
