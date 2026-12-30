import { execFileSync } from "node:child_process";
import { expect, type Locator } from "@playwright/test";
import { test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { createMockIdleAgent } from "../support/helpers/archive-tab";
import { commandCenterRows, openCommandCenter } from "../support/helpers/command-center";
import {
  holdSearchReplies,
  failSearchRequests,
} from "../support/helpers/command-center-file-search";
import { addConnectedHostAndReload, addOfflineHostAndReload } from "../support/helpers/hosts";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { expectAppRoute } from "../support/helpers/route-assertions";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";

async function measureHomeAction(panel: Locator, input: Locator) {
  // Sample the first frame with the local action, not Playwright's polling interval.
  const local = await panel.evaluateHandle((element) => {
    const state = { ms: -1 };
    element.addEventListener(
      "input",
      () => {
        const start = performance.now();
        function sample() {
          const rows = element.querySelectorAll('[role="option"]');
          if (Array.from(rows).some((row) => row.textContent?.trim() === "Home")) {
            state.ms = performance.now() - start;
          } else requestAnimationFrame(sample);
        }
        requestAnimationFrame(sample);
      },
      { once: true },
    );
    return state;
  });
  await input.fill("home");
  await expect(commandCenterRows(panel, { name: "Home", exact: true })).toBeVisible();
  await expect.poll(() => local.evaluate((state) => state.ms)).toBeGreaterThanOrEqual(0);
  return await local.evaluate((state) => state.ms);
}

async function afterReply() {
  await new Promise(requestAnimationFrame);
  await new Promise(requestAnimationFrame);
}

const PRIMARY_HOST_LABEL = "Primary Host";
const SECONDARY_HOST_ID = "host-command-center-workspaces-secondary";
const WORKSPACE_BRANCH = "feature/cmd-k-workspaces";
const AGENT_TITLE = "Fix checkout retries";

test.describe("Command center workspaces", () => {
  test.describe.configure({ timeout: 180_000 });

  test("local actions appear immediately and an empty search waits for Workspace replies", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({ repoPrefix: "pending-search-" });
    try {
      const takeReply = await holdSearchReplies(page, "workspace.archive.list.response");
      await gotoAppShell(page);
      const panel = await openCommandCenter(page);
      const input = panel.getByTestId("command-center-input");
      const loading = panel.getByTestId("command-center-file-search-loading");
      await expect(loading).toBeHidden();
      const localMs = await measureHomeAction(panel, input);
      (await takeReply())();
      await input.fill("");
      await panel.getByTestId("command-center-tab-workspaces").click();
      await expect(loading).toBeHidden();
      const observation = await panel.evaluateHandle((element) => {
        const state = { falseEmpty: 0, active: true };
        let wasEmpty = false;
        function sample() {
          const empty = element instanceof HTMLElement && element.innerText.includes("No matches");
          if (empty && !wasEmpty) state.falseEmpty++;
          wasEmpty = empty;
          if (state.active) requestAnimationFrame(sample);
        }
        sample();
        return state;
      });
      await input.fill("unmatchedzxqv");
      const releaseEmpty = await takeReply();
      await expect(loading).toBeVisible();
      const falseEmpty = await observation.evaluate((state) => {
        state.active = false;
        return state.falseEmpty;
      });
      console.log({ localMs, falseEmpty });
      releaseEmpty();
      await expect(panel.getByText("No matches", { exact: true })).toBeVisible();
      expect(falseEmpty).toBe(0);
    } finally {
      await seeded.cleanup();
    }
  });

  test("reconnecting refreshes a cached empty search after another client archives a match", async ({
    page,
  }) => {
    const gate = await installDaemonWebSocketGate(page);
    const seeded = await seedWorkspace({ repoPrefix: "offline-search-" });
    try {
      await gotoAppShell(page);
      const panel = await openCommandCenter(page);
      await panel.getByTestId("command-center-tab-workspaces").click();
      const input = panel.getByTestId("command-center-input");
      const empty = panel.getByText("No matches", { exact: true });
      await input.fill("zephyrglass");
      await expect(empty).toBeVisible();
      await gate.drop();
      await gate.waitForBlockedConnection();
      await expect(empty).toBeHidden();
      const agent = await createMockIdleAgent(seeded.connection, {
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: "Zephyrglass integration",
      });
      expect(
        (await seeded.connection.workspaceGit.archiveWorkspace(seeded.workspaceId)).error,
      ).toBeNull();
      gate.restore();
      await expect(input).toHaveValue("zephyrglass");
      await expect(commandCenterRows(panel).filter({ hasText: agent.title })).toBeVisible();
      await expect(empty).toBeHidden();
    } finally {
      gate.restore();
      await seeded.cleanup();
    }
  });

  test("an empty cached Workspace search waits for its refresh before reporting no matches", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({ repoPrefix: "cached-search-" });
    try {
      const takeReply = await holdSearchReplies(page, "workspace.archive.list.response");
      await gotoAppShell(page);
      const panel = await openCommandCenter(page);
      await panel.getByTestId("command-center-tab-workspaces").click();
      const input = panel.getByTestId("command-center-input");
      const empty = panel.getByText("No matches", { exact: true });
      const loading = panel.getByTestId("command-center-file-search-loading");
      await input.fill("zxqcached");
      (await takeReply())();
      await expect(empty).toBeVisible();
      await input.clear();
      await expect(empty).toBeHidden();

      // Age the cached answer without advancing debounce or network timers.
      await page.clock.setFixedTime(new Date(Date.now() + 60_000));
      await input.fill("zxqcached");
      const release = await takeReply();
      await page.evaluate(afterReply);
      const prematureEmpty = await empty.isVisible();
      const refreshing = await loading.isVisible();
      release();
      expect(prematureEmpty).toBe(false);
      expect(refreshing).toBe(true);
      await expect(empty).toBeVisible();
      await expect(loading).toBeHidden();
    } finally {
      await seeded.cleanup();
    }
  });

  test("The chosen archived Agent stays selected through a refresh", async ({ page }) => {
    const seeded = await seedWorkspace({ repoPrefix: "cc-archive-" });
    try {
      const target = { cwd: seeded.repoPath, workspaceId: seeded.workspaceId };
      const other = await createMockIdleAgent(seeded.connection, { ...target, title: "Older" });
      const chosen = await createMockIdleAgent(seeded.connection, {
        ...target,
        title: "Find glacialpath",
      });
      expect(
        (await seeded.connection.workspaceGit.archiveWorkspace(seeded.workspaceId)).error,
      ).toBeNull();
      const takeReply = await holdSearchReplies(page, "workspace.archive.list.response");
      await gotoAppShell(page);
      const panel = await openCommandCenter(page);
      await panel.getByTestId("command-center-tab-workspaces").click();
      const input = panel.getByTestId("command-center-input");
      const selected = commandCenterRows(panel, { selected: true });
      await input.fill("glacialpath");
      (await takeReply())();
      await expect(selected).toContainText(seeded.projectDisplayName);
      await input.clear();
      await expect(
        commandCenterRows(panel).filter({ hasText: seeded.projectDisplayName }),
      ).toHaveCount(0);
      await seeded.connection.agent.updateAgent(other.id, { name: "Glacialpath" });
      await page.clock.setFixedTime(new Date(Date.now() + 60_000));
      await input.fill("glacialpath");
      const refresh = await takeReply();
      await expect(selected).toContainText(seeded.projectDisplayName);
      await expect(selected).toContainText(chosen.title);
      await page.keyboard.press("ArrowDown");
      refresh();
      await expect(panel.getByTestId("command-center-file-search-loading")).toBeHidden();
      await expect(selected).toContainText(chosen.title);
      await input.clear();
      await input.fill("glacialpath");
      await expect(selected.getByTestId("command-center-workspace-agent")).toHaveText(
        "Glacialpath",
      );
    } finally {
      await seeded.cleanup();
    }
  });

  test("obsolete archived Workspaces disappear during debounce and stay gone after reversed replies", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({ repoPrefix: "archive-search-" });
    try {
      await createMockIdleAgent(seeded.connection, {
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: "Quasar calibration",
      });
      expect(
        (await seeded.connection.workspaceGit.archiveWorkspace(seeded.workspaceId)).error,
      ).toBeNull();
      const takeReply = await holdSearchReplies(page, "workspace.archive.list.response");
      await gotoAppShell(page);
      const panel = await openCommandCenter(page);
      await panel.getByTestId("command-center-tab-workspaces").click();
      const input = panel.getByTestId("command-center-input");
      const archived = panel.getByTestId(
        `command-center-workspace-${getServerId()}:${seeded.workspaceId}`,
      );
      await input.fill("quasar");
      (await takeReply())();
      await expect(archived).toBeVisible();
      await input.fill("zxqvorphan");
      expect(await archived.isVisible()).toBe(false);
      const releaseOld = await takeReply();
      await input.fill("calibration");
      (await takeReply())();
      await expect(archived).toBeVisible();
      releaseOld();
      await page.evaluate(afterReply);
      await expect(archived).toBeVisible();
    } finally {
      await seeded.cleanup();
    }
  });

  test("failed Workspace search reports the failure and recovers on a new query", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({ repoPrefix: "history-failure-" });
    try {
      await createMockIdleAgent(seeded.connection, {
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: "Quasar calibration",
      });
      expect(
        (await seeded.connection.workspaceGit.archiveWorkspace(seeded.workspaceId)).error,
      ).toBeNull();
      await failSearchRequests(page, "workspace.archive.list.request", "zxqfailed");
      await gotoAppShell(page);
      const panel = await openCommandCenter(page);
      const input = panel.getByTestId("command-center-input");
      await input.fill("zxqfailed");
      const failure = panel.getByText("Could not search archived workspaces.");
      await expect(failure).toBeVisible({ timeout: 15000 });
      await expect(panel.getByText("No matches")).toHaveCount(0);
      await input.fill("quasar");
      await expect(commandCenterRows(panel, { name: /Quasar calibration/ })).toBeVisible();
      await expect(failure).toHaveCount(0);
    } finally {
      await seeded.cleanup();
    }
  });

  test("workspace results show their branch, host, and project and open the workspace", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({
      repoPrefix: "command-center-workspace-",
    });

    try {
      execFileSync("git", ["checkout", "-b", WORKSPACE_BRANCH], {
        cwd: seeded.repoPath,
        stdio: "ignore",
      });
      const refreshed = await seeded.connection.workspaceGit.checkoutRefresh(seeded.repoPath);
      if (!refreshed.success) {
        throw new Error(`Failed to refresh checkout: ${JSON.stringify(refreshed.error)}`);
      }
      await createMockIdleAgent(seeded.connection, {
        cwd: seeded.repoPath,
        workspaceId: seeded.workspaceId,
        title: AGENT_TITLE,
      });

      await gotoAppShell(page);
      await addOfflineHostAndReload(page, {
        serverId: SECONDARY_HOST_ID,
        label: "Secondary Host",
        primaryLabel: PRIMARY_HOST_LABEL,
      });

      const panel = await openCommandCenter(page);
      const row = panel.getByTestId(
        `command-center-workspace-${getServerId()}:${seeded.workspaceId}`,
      );
      await expect(row).toBeVisible({ timeout: 30_000 });
      await expect(row).toContainText(WORKSPACE_BRANCH);

      // The subtitle disambiguates by project: host · project · branch (multi-host).
      const subtitle = row.getByTestId("command-center-workspace-subtitle");
      await expect(subtitle).toContainText(PRIMARY_HOST_LABEL);
      await expect(subtitle).toContainText(seeded.projectDisplayName);
      await expect(subtitle).toContainText(WORKSPACE_BRANCH);

      await expect(panel.getByText("Workspaces", { exact: true })).toBeVisible();

      const input = panel.getByTestId("command-center-input");
      const agentLine = row.getByTestId("command-center-workspace-agent");
      await input.fill(PRIMARY_HOST_LABEL);
      await expect(row).toBeVisible();
      await expect(agentLine).not.toBeVisible();

      await input.fill(WORKSPACE_BRANCH);
      await expect(row).toBeVisible();
      await expect(agentLine).not.toBeVisible();

      const warning = panel.getByText("Could not search workspaces on Secondary Host.");
      const loading = panel.getByTestId("command-center-file-search-loading");
      await expect(warning).toBeVisible();
      await expect(loading).toBeHidden();
      await expect(row).toBeVisible();
      await input.fill("zxqnomatch");
      await expect(warning).toBeVisible();
      await expect(loading).toBeHidden();
      await expect(panel.getByText("No matches")).toHaveCount(0);
      await input.clear();
      await expect(warning).toHaveCount(0);
      await expect(loading).toBeHidden();
      await expect(row).toBeVisible();

      // Agent working directories remain searchable without exposing the path in the row.
      await input.fill(seeded.repoPath);
      await expect(row).toBeVisible();
      await expect(agentLine).toContainText(AGENT_TITLE);
      await expect(agentLine).not.toContainText(seeded.repoPath);

      // The project name is part of the workspace searchText.
      await input.fill(seeded.projectDisplayName);
      await expect(row).toBeVisible();

      await input.fill(AGENT_TITLE);
      await expect(row).toBeVisible();
      await expect(agentLine).toContainText(AGENT_TITLE);

      await input.fill(WORKSPACE_BRANCH);
      await page.keyboard.press("Enter");

      await expectAppRoute(page, buildHostWorkspaceRoute(getServerId(), seeded.workspaceId), {
        timeout: 30_000,
      });
    } finally {
      await seeded.cleanup();
    }
  });

  test("single-host workspace subtitle omits the host and shows project · branch", async ({
    page,
  }) => {
    const seeded = await seedWorkspace({
      repoPrefix: "command-center-workspace-single-",
    });

    try {
      execFileSync("git", ["checkout", "-b", WORKSPACE_BRANCH], {
        cwd: seeded.repoPath,
        stdio: "ignore",
      });
      const refreshed = await seeded.connection.workspaceGit.checkoutRefresh(seeded.repoPath);
      if (!refreshed.success) {
        throw new Error(`Failed to refresh checkout: ${JSON.stringify(refreshed.error)}`);
      }

      // No secondary host: with a single host, the host label is gated away.
      await gotoAppShell(page);

      const panel = await openCommandCenter(page);
      const row = panel.getByTestId(
        `command-center-workspace-${getServerId()}:${seeded.workspaceId}`,
      );
      await expect(row).toBeVisible({ timeout: 30_000 });

      const subtitle = row.getByTestId("command-center-workspace-subtitle");
      await expect(subtitle).toHaveText(`${seeded.projectDisplayName} · ${WORKSPACE_BRANCH}`);
    } finally {
      await seeded.cleanup();
    }
  });
});

test.describe("Command center workspaces: compact Chinese search", () => {
  test.use({ locale: "zh-CN", viewport: { width: 320, height: 640 } });

  test("an offline Host does not mask pending replies and rejoins the current search", async ({
    page,
  }) => {
    const secondary = await startIsolatedHostDaemon(SECONDARY_HOST_ID);
    let remote: Awaited<ReturnType<typeof seedWorkspace>> | undefined;
    try {
      remote = await seedWorkspace({ repoPrefix: "comet-", port: secondary.port });
      await createMockIdleAgent(remote.connection, {
        cwd: remote.repoPath,
        workspaceId: remote.workspaceId,
        title: "Quasar calibration",
      });
      expect(
        (await remote.connection.workspaceGit.archiveWorkspace(remote.workspaceId)).error,
      ).toBeNull();
      let offline = true;
      await page.routeWebSocket(wsRoutePatternForPort(String(secondary.port)), async (socket) => {
        if (offline) await socket.close();
        else socket.connectToServer();
      });
      const takeReply = await holdSearchReplies(page, "workspace.archive.list.response");
      await gotoAppShell(page);
      await addConnectedHostAndReload(page, {
        serverId: secondary.serverId,
        port: secondary.port,
        label: "Secondary Host",
      });
      await page.getByRole("button", { name: "打开菜单", exact: true }).click();
      const panel = await openCommandCenter(page);
      const input = panel.getByTestId("command-center-input");
      const loading = panel.getByTestId("command-center-file-search-loading");
      const warning = panel.getByText("无法在以下主机上搜索工作区：Secondary Host。");
      await input.fill("quasar");
      const release = await takeReply();
      await expect(warning).toBeVisible();
      await expect(loading).toBeVisible();
      release();
      await expect(loading).toBeHidden();
      await expect(warning).toBeVisible();
      await expect(panel.getByText("没有匹配项")).toHaveCount(0);
      offline = false;
      const releaseRetry = await takeReply();
      await expect(warning).toHaveCount(0);
      await expect(loading).toBeVisible();
      releaseRetry();
      const archived = commandCenterRows(panel, { name: /Quasar calibration/ });
      await expect(archived).toBeVisible();
      await expect(loading).toBeHidden();
      await expect(archived).toContainText(/刚刚|秒前|分钟前/);
    } finally {
      await remote?.cleanup();
      await secondary.close();
    }
  });
});
