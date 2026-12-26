import { basename } from "node:path";
import type { WebSocketRoute } from "@playwright/test";
import { getE2EDaemonPort, wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { getServerId } from "../support/helpers/server-id";
import { expect, test } from "../support/fixtures";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";

test.describe.configure({ timeout: 180_000 });
test.use({ viewport: { width: 320, height: 640 }, isMobile: true, hasTouch: true });

for (const locale of ["en", "zh-CN"] as const) {
  test.describe(locale, () => {
    test.use({ locale });
    test("touch targets the chosen Host when recent Projects share a name", async ({
      page,
    }, testInfo) => {
      const desk = await startIsolatedHostDaemon("recent-desk");
      const lab = await startIsolatedHostDaemon("recent-lab");
      const local = await seedWorkspace({ repoPrefix: "recent-local-", port: desk.port });
      const remote = await seedWorkspace({ repoPrefix: "recent-remote-", port: lab.port });
      const other = await seedWorkspace({ repoPrefix: "recent-other-", port: desk.port });
      try {
        await local.connection.workspaceGit.renameProject(local.projectId, "Atlas");
        await remote.connection.workspaceGit.renameProject(remote.projectId, "Atlas");
        await other.connection.workspaceGit.renameProject(other.projectId, "Atlas");
        await seedSavedSettingsHosts(page, [
          { serverId: desk.serverId, label: "Desk", endpoint: `127.0.0.1:${desk.port}` },
          { serverId: lab.serverId, label: "Lab", endpoint: `127.0.0.1:${lab.port}` },
        ]);
        const home = buildHostWorkspaceRoute(desk.serverId, local.workspaceId);
        await page.goto(home);
        const openMenu = page.getByRole("button", {
          name: locale === "en" ? "Open menu" : "打开菜单",
          exact: true,
        });
        await openMenu.tap();
        await expect(
          page.getByTestId(`sidebar-workspace-row-${lab.serverId}:${remote.workspaceId}`),
        ).toBeVisible();
        const footer = page.getByTestId("compact-sidebar-footer");
        const project = page.getByRole("button", { name: "Workspace project", exact: true });
        const host = page.getByTestId("host-picker-trigger");
        await expect(footer.getByTestId("sidebar-global-new-workspace")).toBeInViewport({
          ratio: 1,
        });
        await page.screenshot({ path: testInfo.outputPath("footer.png"), animations: "disabled" });
        const start = Date.now();
        await footer.getByTestId("sidebar-global-new-workspace").tap();
        await expect(project).toContainText("Atlas");
        await expect(host).toContainText("Desk");
        console.log("normal creation ms", Date.now() - start);
        const draft = page.getByRole("textbox", {
          name: locale === "en" ? "Message agent..." : "给 Agent 发消息...",
        });
        await draft.fill("Preserve this request");
        await page.goBack();
        await expect(page).toHaveURL(home);
        await openMenu.tap();
        const recent = footer.getByRole("button", {
          name: locale === "en" ? "Recent projects" : "最近的项目",
        });
        await expect(recent).toBeVisible();
        await recent.tap();
        await expect(page.getByRole("menuitem")).toHaveCount(3);
        await page.screenshot({ path: testInfo.outputPath("recent.png"), animations: "disabled" });
        const deskChoices = page.getByRole("menuitem", { name: /Atlas.*Desk/ });
        for (const workspace of [local, other]) {
          const name = basename(workspace.repoPath);
          const choice = deskChoices.filter({ hasText: name });
          await expect(choice).toBeInViewport({ ratio: 1 });
          await expect(choice).toHaveAccessibleName(new RegExp(name + "$"));
          expect(await choice.evaluate((row) => row.scrollWidth <= row.clientWidth)).toBe(true);
        }
        await page.getByRole("menuitem", { name: /Atlas.*Lab/ }).tap();
        await expect(project).toContainText("Atlas");
        await expect(host).toContainText("Lab");
        expect(new URL(page.url()).searchParams.get("projectId")).toBe(remote.projectId);
        await expect(draft).toHaveValue("Preserve this request");
        await page.screenshot({ path: testInfo.outputPath("compact.png"), animations: "disabled" });
        await page.setViewportSize({ width: 1280, height: 800 });
        await expect(page.getByTestId("compact-sidebar-footer")).toHaveCount(0);
        await expect(project).toContainText("Atlas");
        await expect(host).toContainText("Lab");
        await page.screenshot({ path: testInfo.outputPath("desktop.png"), animations: "disabled" });
      } finally {
        await other.cleanup();
        await local.cleanup();
        await remote.cleanup();
        await desk.close();
        await lab.close();
      }
    });
  });
}

test("a disconnect removes the last recent target and keyboard selection recovers", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "recent-reconnect-" });
  try {
    let offline = false;
    const connections = new Set<WebSocketRoute>();
    await page.routeWebSocket(wsRoutePatternForPort(getE2EDaemonPort()), async (socket) => {
      if (offline) {
        await socket.close();
        return;
      }
      socket.connectToServer();
      connections.add(socket);
    });
    const home = buildHostWorkspaceRoute(getServerId(), workspace.workspaceId);
    await page.goto(home);
    await page.getByRole("button", { name: "Open menu", exact: true }).tap();
    const recent = page.getByRole("button", { name: "Recent projects" });
    await recent.press("Enter");
    const target = page.getByRole("menuitem", { name: workspace.projectDisplayName });
    await expect(target).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(recent).toBeFocused();
    await expect(page).toHaveURL(home);
    await recent.press("Enter");
    await expect(target).toBeVisible();
    offline = true;
    for (const socket of connections) await socket.close();
    await expect(target).toBeHidden();
    await expect(recent).toBeHidden();
    await expect(page.getByTestId("sidebar-global-new-workspace")).toBeEnabled();
    offline = false;
    await expect(recent).toBeVisible({ timeout: 30_000 });
    await recent.press("Enter");
    await expect(target).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("button", { name: "Workspace project" })).toContainText(
      workspace.projectDisplayName,
    );
    await page.goBack();
    await expect(page).toHaveURL(home);
  } finally {
    await workspace.cleanup();
  }
});
