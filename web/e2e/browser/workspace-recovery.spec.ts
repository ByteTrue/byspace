import { expect, test } from "../support/fixtures";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { composerLocator } from "../support/helpers/composer";

async function archive(workspace: SeededWorkspace) {
  const { id } = await workspace.connection.agent.createAgent({
    provider: "mock",
    cwd: workspace.repoPath,
    workspaceId: workspace.workspaceId,
    title: "Atlas",
    modeId: "load-test",
    model: "ten-second-stream",
  });
  await workspace.connection.agent.archiveAgent(id);
  return id;
}

for (const compact of [false, true]) {
  test.describe(compact ? "compact" : "desktop", () => {
    test.use({
      viewport: compact ? { width: 390, height: 844 } : { width: 1440, height: 900 },
      isMobile: compact,
      hasTouch: compact,
      colorScheme: compact ? "light" : "dark",
    });
    test("launcher and recovery belong to the selected host", async ({ page }, info) => {
      test.setTimeout(120_000);
      const desk = await startIsolatedHostDaemon("recovery-desk");
      const lab = await startIsolatedHostDaemon("recovery-lab");
      const local = await seedWorkspace({ repoPrefix: "desk-", port: desk.port });
      const other = await seedWorkspace({ repoPrefix: "lab-", port: lab.port });
      const blank = await seedWorkspace({ repoPrefix: "blank-", port: desk.port });
      try {
        const id = await archive(local);
        const before = (await local.connection.agent.fetchAgent({ agentId: id }))?.agent.archivedAt;
        expect(before).toBeTruthy();
        const foreign = await archive(other);
        const seedHosts = () =>
          seedSavedSettingsHosts(
            page,
            [desk, lab].map((host) => ({
              serverId: host.serverId,
              label: "Studio",
              endpoint: `127.0.0.1:${host.port}`,
            })),
          );
        const route = buildHostWorkspaceRoute(desk.serverId, local.workspaceId);

        const shot = async (name: string) => {
          console.log(
            info.titlePath,
            page.url(),
            name,
            id,
            foreign,
            await page.evaluate(() => document.activeElement?.getAttribute("data-testid")),
          );
          await page.screenshot({ path: info.outputPath(name + ".png"), animations: "disabled" });
        };
        const agent = page.getByTestId("workspace-new-tab-agent");
        await seedHosts();
        await page.goto(buildHostWorkspaceRoute(desk.serverId, blank.workspaceId));
        await expect(agent).toBeFocused();
        await expect(composerLocator(page)).toHaveCount(0);
        await shot("blank");
        await page.getByTestId("workspace-header-menu-trigger").click();
        await expect(page.getByTestId("workspace-header-archived-agents")).toBeDisabled();
        await shot("unavailable");
        await seedHosts();
        await page.goto(route);
        await expect(agent).toBeFocused();
        await expect(composerLocator(page)).toHaveCount(0);
        await expect(page.getByTestId("workspace-archived-agent-" + id)).toBeVisible();
        await expect(page.getByTestId("workspace-archived-agent-" + foreign)).toHaveCount(0);
        await shot("launcher");
        await page.keyboard.press("ArrowDown");
        await expect(page.getByTestId("workspace-new-tab-terminal")).toBeFocused();
        await page.keyboard.press("ArrowUp");
        await page.keyboard.press("Enter");
        const composer = composerLocator(page);
        await composer.fill("Unsent");
        await shot("draft");
        const header = page.getByTestId("workspace-header-menu-trigger");
        await header.click();
        const reopen = page.getByTestId("workspace-header-reopen-closed-tab");
        await expect(reopen).toBeDisabled();
        await shot("header");
        await page.keyboard.press("Escape");
        await expect(header).toBeFocused();
        if (!compact) {
          await page
            .getByTestId("workspace-new-tab-button")
            .filter({ visible: true })
            .first()
            .click();
          await expect(page.getByTestId("workspace-new-tab-menu-reopen-closed")).toBeDisabled();
          await shot("new-tab");
          await page.keyboard.press("Escape");
        }
        await header.click();
        await page.getByTestId("workspace-header-archived-agents").click();
        await expect(page.getByTestId("workspace-archived-agent-" + foreign)).toHaveCount(0);
        const archived = page
          .getByTestId("workspace-archived-agent-" + id)
          .filter({ visible: true });
        await expect(archived).toBeVisible();
        await shot("archives");
        await archived.click();
        await expect(page.getByText("This agent is archived")).toBeVisible();
        await shot("opened");
        if (compact) {
          await page.getByTestId("workspace-tab-switcher-trigger").click();
          const menu = "workspace-tab-menu-agent_" + id;
          await page.getByTestId(menu + "-trigger").click();
          await page.getByTestId(menu + "-close").click();
          await page.keyboard.press("Escape");
        } else {
          await page.getByTestId("workspace-tab-agent_" + id).hover();
          await page.getByTestId("workspace-agent-close-" + id).click();
        }
        await expect(composer).toHaveValue("Unsent");
        if (compact) await header.click();
        else
          await page
            .getByTestId("workspace-new-tab-button")
            .filter({ visible: true })
            .first()
            .click();
        const action = compact ? reopen : page.getByTestId("workspace-new-tab-menu-reopen-closed");
        await expect(action).toBeEnabled();
        await shot("reopen");
        await action.press("Enter");
        await expect(page.getByText("This agent is archived")).toBeVisible();
        await header.click();
        await expect(reopen).toBeDisabled();
        await shot("consumed");
        await expect(page).toHaveURL(route);
        expect((await local.connection.agent.fetchAgent({ agentId: id }))?.agent.archivedAt).toBe(
          before,
        );
        await seedHosts();
        await page.goto(buildHostWorkspaceRoute(lab.serverId, other.workspaceId));
        await expect(agent).toBeFocused();
        await expect(page.getByTestId("workspace-archived-agent-" + id)).toHaveCount(0);
        await page.getByTestId("workspace-archived-agent-" + foreign).click();
        await expect(page.getByText("This agent is archived")).toBeVisible();
        await shot("other-host");
      } finally {
        await Promise.all([blank.cleanup(), local.cleanup(), other.cleanup()]);
        await Promise.all([desk.close(), lab.close()]);
      }
    });
  });
}
