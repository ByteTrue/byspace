import { test, expect } from "../support/fixtures";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { getServerId } from "../support/helpers/server-id";

import { waitForConfirm } from "../support/helpers/confirm-dialog";
import { openMobileAgentSidebar } from "../support/helpers/sidebar";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
for (const width of [1440, 390])
  test(
    "Archive and Remove project warn before stopping a running agent at width " + width,
    async ({ page, e2eWorkerConnection: c }) => {
      test.setTimeout(120000);
      const w = await seedWorkspace({ repoPrefix: "wg-baseline-" });
      try {
        const { workspace: owned, error } = await c.workspaceGit.createWorkspace({
          source: {
            kind: "worktree",
            cwd: w.repoPath,
            action: "branch-off",
            refName: "main",
            branchName: "wg-side",
            worktreeSlug: "wg-side",
          },
        });
        if (!owned) throw Error(String(error));
        const registrations = () =>
          execFileSync("git", ["worktree", "list", "--porcelain"], {
            cwd: w.repoPath,
            encoding: "utf8",
          });
        const before = registrations();
        const dirty = owned.workspaceDirectory + "/dirty.txt";
        writeFileSync(dirty, "preserve");
        const id = getServerId() + ":" + w.workspaceId;
        const row = page.getByTestId("sidebar-workspace-row-" + id);
        await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        const gate = await installDaemonWebSocketGate(page);
        await page.goto(buildHostWorkspaceRoute(getServerId(), w.workspaceId));
        if (width === 390) await openMobileAgentSidebar(page);
        await expect(row).toBeVisible();
        const term = await c.terminal.createTerminal(w.repoPath, "Cancel check", undefined, {
          workspaceId: w.workspaceId,
        });
        const terminalId = term.terminal!.id;
        const a = await c.agent.createAgent({
          provider: "mock",
          modeId: "load-test",
          model: "one-minute-stream",
          initialPrompt: "Running",
          workspaceId: w.workspaceId,
          cwd: w.repoPath,
        });
        const readAgent = () => c.agent.fetchAgent({ agentId: a.id });
        await expect.poll(readAgent).toMatchObject({ agent: { status: "running" } });
        const openRemoval = async () => {
          await page.locator('[data-testid^="sidebar-project-row-"]').first().hover();
          await page.locator('[data-testid^="sidebar-project-kebab-"]').first().click();
          await page.locator('[data-testid^="sidebar-project-menu-remove-"]').first().click();
          return waitForConfirm(page);
        };
        const prompt = await openRemoval();
        expect(prompt.message()).toContain("1 running agent");
        expect(prompt.message()).toContain("wg-side");
        expect(prompt.message()).toContain("Uncommitted changes");
        await test
          .info()
          .attach("project-" + width, { body: await page.screenshot(), contentType: "image/png" });
        await prompt.dismiss();
        await expect(row).toBeVisible();
        expect(readFileSync(dirty, "utf8")).toBe("preserve");
        expect(await readAgent()).toMatchObject({ agent: { status: "running" } });
        await row.hover();
        await page.getByTestId("sidebar-workspace-kebab-" + id).click();
        await page.getByTestId("sidebar-workspace-menu-archive-" + id).click();
        const warning = await waitForConfirm(page);
        expect(warning.message()).toContain("1 running agent");
        expect(warning.message()).toContain("1 terminal");
        await test
          .info()
          .attach("archive-" + width, { body: await page.screenshot(), contentType: "image/png" });
        await warning.dismiss();
        // An older host ignores unknown fields on its destructive requests.
        // Neither preview may ever use a mutation RPC, even when canceled.
        for (const operation of ["workspace.archive", "project.remove"]) {
          expect(gate.getConnectionRequestCount(operation + ".preview.request")).toBe(1);
          expect(gate.getConnectionRequestCount(operation + ".request")).toBe(0);
          expect(gate.getConnectionRequestCount(operation + ".commit.request")).toBe(0);
        }
        await expect(row).toBeVisible();
        await expect(page).toHaveURL(new RegExp(w.workspaceId));
        expect(await readAgent()).toMatchObject({ agent: { status: "running" } });
        expect(
          (
            await c.terminal.listTerminals(undefined, undefined, { workspaceId: w.workspaceId })
          ).terminals.map((t) => t.id),
        ).toContain(terminalId);
        expect(readFileSync(dirty, "utf8")).toBe("preserve");
        expect(registrations()).toEqual(before);
        await row.hover();
        await page.getByTestId("sidebar-workspace-kebab-" + id).click();
        await page.getByTestId("sidebar-workspace-menu-archive-" + id).click();
        const accepted = await waitForConfirm(page);
        expect(accepted.message()).toContain("1 running agent");
        await accepted.accept();
        await expect
          .poll(async () =>
            (await c.workspaceGit.fetchWorkspaces()).entries.map((entry) => entry.id),
          )
          .not.toContain(w.workspaceId);
        expect(readFileSync(dirty, "utf8")).toBe("preserve");
        expect(registrations()).toEqual(before);
        if (
          width === 390 &&
          !(await page.locator('[data-testid^="sidebar-project-row-"]').first().isVisible())
        )
          await openMobileAgentSidebar(page);
        const stale = await openRemoval();
        writeFileSync(dirty, "edited during review");
        await stale.accept();
        await expect(
          page.getByText("Could not confirm Project removal.", { exact: false }).first(),
        ).toBeVisible();
        expect(registrations()).toEqual(before);
        expect(readFileSync(dirty, "utf8")).toBe("edited during review");
        const retry = await openRemoval();
        expect(retry.message()).toContain("Uncommitted changes");
        await retry.accept();
        await expect(page.locator('[data-testid^="sidebar-project-row-"]')).toHaveCount(0);
        expect(readFileSync(dirty, "utf8")).toBe("edited during review");
        expect(registrations()).toEqual(before);
      } finally {
        await w.cleanup();
      }
    },
  );
