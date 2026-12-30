import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { expect, test } from "../support/fixtures";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { buildSchedulesRoute } from "../../src/utils/host-routes";

function dailyAfter(hours: number) {
  const at = new Date(Date.now() + hours * 3600000);
  return {
    type: "cron" as const,
    expression: `${at.getUTCMinutes()} ${at.getUTCHours()} * * *`,
    timezone: "UTC",
  };
}

for (const width of [1280, 390]) {
  test(`schedule timing follows the selected schedule across disconnect at ${width}px`, async ({
    page,
  }, info) => {
    await page.setViewportSize({ width, height: 844 });
    const workspace = await seedWorkspace({
      repoPrefix: "schedule-timing-",
      repo: { withRemote: false },
    });
    const { schedules } = workspace.connection;
    const ids: string[] = [];
    try {
      const create = async (name: string, hours: number) => {
        const { schedule } = await schedules.scheduleCreate({
          name,
          prompt: "Check build",
          cadence: dailyAfter(hours),
          target: {
            type: "new-agent",
            config: {
              provider: "mock",
              model: "ten-second-stream",
              modeId: "load-test",
              cwd: workspace.repoPath,
            },
          },
          maxRuns: 2,
          runOnCreate: false,
        });
        if (!schedule) throw new Error("Missing schedule");
        ids.push(schedule.id);
        return schedule;
      };
      const paused = await create("Paused schedule", 4);
      await schedules.schedulePause({ id: paused.id });
      const other = await create("Other schedule", 3);
      const selected = await create("Build report", 2);
      let offline = false;
      let hold = false;
      const delayed = Promise.withResolvers<void>();
      const replies: Array<() => void> = [];
      const socket = Promise.withResolvers<import("@playwright/test").WebSocketRoute>();
      await page.routeWebSocket(daemonWsRoutePattern(), async (browser) => {
        if (offline) {
          await browser.close();
          return;
        }
        const server = browser.connectToServer();
        server.onMessage((message) => {
          if (hold && message.toString().includes("schedule.list.response")) {
            replies.push(browser.send.bind(browser, message));
            delayed.resolve();
            return;
          }
          browser.send(message);
        });
        socket.resolve(browser);
      });
      await page.goto(buildSchedulesRoute());
      const row = page.getByTestId("schedule-row-" + selected.id);
      await expect(row).toContainText("Next run in 2h");
      offline = true;
      await (await socket.promise).close({ code: 1012 });
      await expect(row).toContainText("Offline estimate", { timeout: 4000 });
      await expect(page.getByTestId("schedule-row-" + paused.id)).toContainText(
        "Next run unavailable",
      );
      await page.screenshot({ path: info.outputPath("offline.png") });
      await row.click();
      const sheet = page.getByTestId("schedule-form-sheet");
      await expect(sheet).toContainText("Offline estimate");
      const { schedule: updated } = await schedules.scheduleUpdate({
        id: selected.id,
        expectedRevision: selected.revision,
        cadence: dailyAfter(5),
      });
      if (!updated) throw new Error("Missing update");
      hold = true;
      offline = false;
      await delayed.promise;
      const cancel = page.getByRole("button", { name: "Cancel", exact: true });
      await cancel.click();
      await page.getByTestId("schedule-row-" + other.id).click();
      await expect(page.getByTestId("schedule-name-input")).toHaveValue("Other schedule");
      await expect(sheet).toContainText("Next run unavailable");
      hold = false;
      // Host bootstrap can also request schedules. Deliver the oldest reply last.
      for (const release of replies.toReversed()) release();
      await expect(sheet.locator("time")).toHaveAttribute("datetime", other.nextRunAt!);
      await cancel.click();
      await row.click();
      await expect(sheet.locator("time")).toHaveAttribute("datetime", updated.nextRunAt!, {
        timeout: 30000,
      });
      await expect(sheet).not.toContainText("Offline estimate");
      await expect(page.getByTestId("schedule-max-runs-input")).toHaveValue("2");
      await page.screenshot({ path: info.outputPath("reconnected.png") });
      await page.getByRole("button", { name: "Cancel", exact: true }).click();
      await expect(row).toContainText("Next run in 5h");

      for (const id of ids) expect((await schedules.scheduleLogs({ id })).runs).toEqual([]);
    } finally {
      for (const id of ids) await schedules.scheduleDelete({ id });
      await workspace.cleanup();
    }
  });
}
