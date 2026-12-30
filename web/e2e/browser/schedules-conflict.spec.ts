import type { DaemonConnection } from "@/daemon/daemon-connection";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { expect, test } from "../support/fixtures";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { buildSchedulesRoute } from "../../src/utils/host-routes";

for (const width of [1280, 390]) {
  test(`review and explicitly reapply a schedule edit at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 844 });
    const workspace = await seedWorkspace({
      repoPrefix: "schedule-conflict-",
      repo: { withRemote: false },
    });
    const { schedules } = workspace.connection;
    try {
      const { schedule } = await schedules.scheduleCreate({
        name: "Original",
        prompt: "Original prompt",
        cadence: { type: "cron", expression: "0 9 1 1 *", timezone: "Asia/Shanghai" },
        target: {
          type: "new-agent",
          config: {
            provider: "mock",
            model: "ten-second-stream",
            modeId: "load-test",
            cwd: workspace.repoPath,
            archiveOnFinish: false,
          },
        },
        maxRuns: 3,
        runOnCreate: false,
      });
      if (!schedule) throw new Error("Missing schedule");
      const { id } = schedule;
      try {
        await page.goto(buildSchedulesRoute());
        const row = page.getByTestId("schedule-row-" + id);
        await row.click();
        const input = page.getByTestId("schedule-name-input");
        const save = page.getByTestId("schedule-form-submit");
        const inspect = page.getByRole("button", { name: "Review latest" });
        const reapply = page.getByRole("button", { name: "Reapply my changes" });
        await input.fill("My draft");
        await expect(save).toBeEnabled();
        const { schedule: first } = await schedules.scheduleUpdate({
          id,
          expectedRevision: schedule.revision,
          name: "Newer edit",
          prompt: "Updated prompt",
        });
        if (!first) throw new Error("Missing first edit");
        await save.click();
        await expect(page.getByRole("alert")).toContainText("This schedule changed");
        await expect(input).toHaveValue("My draft");
        await expect(page.getByTestId("schedule-project-trigger")).toContainText(
          workspace.projectDisplayName,
        );
        await expect(save).toBeDisabled();
        await inspect.click();
        await expect(page.getByTestId("schedule-latest")).toContainText("Newer edit");
        await page.screenshot({ path: info.outputPath("conflict.png"), animations: "disabled" });
        await reapply.click();
        await expect(input).toHaveValue("My draft");
        await expect(page.getByTestId("schedule-prompt-input")).toHaveValue("Updated prompt");
        expect((await schedules.scheduleInspect({ id })).schedule).toEqual(first);
        const { schedule: second } = await schedules.scheduleUpdate({
          id,
          expectedRevision: first.revision,
          name: "Changed again",
          maxRuns: 2,
        });
        if (!second) throw new Error("Missing second edit");
        await save.click();
        await inspect.click();
        await expect(page.getByTestId("schedule-latest")).toContainText("Changed again");
        await reapply.click();
        await expect(page.getByTestId("schedule-max-runs-input")).toHaveValue("2");
        expect((await schedules.scheduleInspect({ id })).schedule).toEqual(second);
        await save.click();
        await expect(input).toBeHidden();
        await expect(row).toContainText("My draft");
        const { schedule: saved } = await schedules.scheduleInspect({ id });
        expect(saved).toMatchObject({
          id,
          name: "My draft",
          prompt: first.prompt,
          maxRuns: 2,
          cadence: schedule.cadence,
          target: schedule.target,
          nextRunAt: schedule.nextRunAt,
          runs: [],
        });
        if (!saved) throw new Error("Missing saved edit");
        await row.click();
        await input.fill("Discard me");
        const { schedule: last } = await schedules.scheduleUpdate({
          id,
          expectedRevision: saved.revision,
          name: "Keep this",
        });
        await save.click();
        await page.getByRole("button", { name: "Discard draft" }).click();
        await expect(input).toBeHidden();
        expect((await schedules.scheduleInspect({ id })).schedule).toEqual(last);
        await row.click();
        await input.fill("Deleted elsewhere");
        await schedules.scheduleDelete({ id });
        await save.click();
        await expect(page.getByRole("alert")).toContainText("Schedule not found");
        await expect(input).toHaveValue("Deleted elsewhere");
        await expect(inspect).toBeHidden();
        expect((await schedules.scheduleList()).schedules.map((s) => s.id)).not.toContain(id);
      } finally {
        if ((await schedules.scheduleList()).schedules.some((s) => s.id === id))
          await schedules.scheduleDelete({ id });
      }
    } finally {
      await workspace.cleanup();
    }
  });
}

test("offline and out-of-scope edits keep the draft without showing another author's data", async ({
  page,
}, info) => {
  const workspace = await seedWorkspace({ repoPrefix: "edit-scope-" });
  try {
    const admin = await connectToDaemon<DaemonConnection>({ connectionIdPrefix: "scope-owner" });
    try {
      const { schedules } = workspace.connection;
      const { schedule } = await schedules.scheduleCreate({
        name: "Original",
        prompt: "Before",
        cadence: { type: "cron", expression: "0 9 1 1 *" },
        target: {
          type: "new-agent",
          config: {
            provider: "mock",
            model: "ten-second-stream",
            modeId: "load-test",
            cwd: workspace.repoPath,
          },
        },
        runOnCreate: false,
      });
      if (!schedule) throw new Error("Missing schedule");
      const { id } = schedule;
      try {
        const existing = new Set(
          (await admin.listConnectedClients()).sessions.map((s) => s.sessionId),
        );
        let offline = false;
        const socket = Promise.withResolvers<import("@playwright/test").WebSocketRoute>();
        await page.routeWebSocket(daemonWsRoutePattern(), async (browser) => {
          if (offline) {
            await browser.close();
            return;
          }
          browser.connectToServer();
          socket.resolve(browser);
        });
        await page.goto(buildSchedulesRoute());
        await page.getByTestId("schedule-row-" + id).click();
        const input = page.getByTestId("schedule-name-input");
        const save = page.getByTestId("schedule-form-submit");
        await input.fill("Unsaved");
        await expect(save).toBeEnabled();
        offline = true;
        await (await socket.promise).close({ code: 1012 });
        await expect(page.getByRole("alert")).toContainText("Host offline");
        await expect(input).toHaveValue("Unsaved");
        await expect(save).toBeDisabled();
        await page.screenshot({ path: info.outputPath("offline.png") });
        const { schedule: saved } = await schedules.scheduleUpdate({
          id,
          expectedRevision: schedule.revision,
          prompt: "Private changed prompt",
        });
        offline = false;
        await expect(save).toBeEnabled({ timeout: 30000 });
        const sessions = (await admin.listConnectedClients()).sessions.filter(
          (s) => !existing.has(s.sessionId),
        );
        expect(sessions).toHaveLength(1);
        const sessionId = sessions[0].sessionId;
        expect(
          (
            await admin.setAccessSessionScope({
              sessionId,
              scope: { pathPrefixes: [workspace.repoPath + "-other"] },
            })
          ).updated,
        ).toBe(true);
        await save.click();
        await expect(page.getByRole("alert")).toContainText("no longer have access");
        await expect(page.getByText("Private changed prompt")).toHaveCount(0);
        await expect(page.getByRole("button", { name: "Review latest" })).toBeHidden();
        await expect(input).toHaveValue("Unsaved");
        await page.screenshot({ path: info.outputPath("denied.png") });
        expect((await schedules.scheduleInspect({ id })).schedule).toEqual(saved);
        expect((await admin.setAccessSessionScope({ sessionId, scope: null })).updated).toBe(true);
        await save.click();
        await expect(page.getByRole("alert")).toContainText("This schedule changed");
        await expect(input).toHaveValue("Unsaved");
      } finally {
        await schedules.scheduleDelete({ id });
      }
    } finally {
      await admin.close();
    }
  } finally {
    await workspace.cleanup();
  }
});
