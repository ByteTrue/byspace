import { expect, test as base, type Page } from "../support/fixtures";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { createMockIdleAgent } from "../support/helpers/archive-tab";
import {
  startIsolatedHostDaemon,
  type IsolatedHostDaemon,
} from "../support/helpers/isolated-host-daemon";
import {
  connectSeedConnection,
  seedWorkspace,
  type SeededWorkspace,
} from "../support/helpers/seed-connection";
import { seedSavedSettingsHosts } from "../support/helpers/settings";
import { buildHostAgentDetailRoute } from "@/utils/host-routes";

interface Conversation {
  host: IsolatedHostDaemon;
  workspace: SeededWorkspace;
  agentId: string;
}

const test = base.extend<{ conversation: Conversation }>({
  conversation: async ({ e2eWorker }, provide) => {
    void e2eWorker;
    const host = await startIsolatedHostDaemon("heartbeat-host");
    try {
      const workspace = await seedWorkspace({
        repoPrefix: "heartbeats-",
        port: host.port,
        git: false,
      });
      try {
        const agent = await createMockIdleAgent(workspace.connection, {
          cwd: workspace.repoPath,
          workspaceId: workspace.workspaceId,
          title: "Release review",
        });
        await provide({ host, workspace, agentId: agent.id });
      } finally {
        await workspace.cleanup();
      }
    } finally {
      await host.close();
    }
  },
});

async function openConversation(page: Page, { host, workspace, agentId }: Conversation) {
  await seedSavedSettingsHosts(page, [
    { serverId: host.serverId, label: "Review host", endpoint: "127.0.0.1:" + host.port },
  ]);
  await page.goto(buildHostAgentDetailRoute(host.serverId, agentId, workspace.workspaceId));
  await expect(page.getByTestId("message-input-root").filter({ visible: true })).toBeVisible();
}

async function heartbeat({ workspace, agentId }: Conversation, prompt: string) {
  const result = await workspace.connection.schedules.scheduleCreate({
    prompt,
    target: { type: "agent", agentId },
    cadence: { type: "cron", expression: "15 9 * * 1-5", timezone: "Asia/Shanghai" },
    runOnCreate: false,
  });
  if (!result.schedule) throw new Error(result.error ?? "Heartbeat creation failed");
  return result.schedule;
}

test("edit timing validates and saves only the current Heartbeat", async ({
  page,
  conversation,
}) => {
  const { connection } = conversation.workspace;
  const current = await heartbeat(conversation, "Review blockers");
  const before = await connection.agent.fetchAgents({ scope: "active" });
  await openConversation(page, conversation);
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  const edit = page.getByRole("button", { name: "Edit timing", exact: true });
  const input = page.getByRole("textbox", { name: "Cron expression" });
  const save = page.getByRole("button", { name: "Save changes", exact: true });
  await pill.click();
  await expect(edit).toBeVisible({ timeout: 3000 });
  await edit.click();
  await expect(input).toHaveValue("15 9 * * 1-5");
  await input.fill("61 9 * * *");
  await expect(save).toBeDisabled();
  await input.fill("0 11 * * *");
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await pill.click();
  await edit.click();
  await expect(input).toHaveValue("15 9 * * 1-5");
  await input.fill("30 10 * * *");
  await save.click();
  await expect(input).toBeHidden();
  await pill.click();
  await expect(page.getByRole("dialog")).toContainText("30 10 * * *", { timeout: 5000 });
  const { schedules } = await connection.schedules.scheduleList();
  expect(schedules).toMatchObject([
    {
      id: current.id,
      prompt: current.prompt,
      target: current.target,
      cadence: { type: "cron", expression: "30 10 * * *", timezone: "Asia/Shanghai" },
    },
  ]);
  expect(
    (await connection.agent.fetchAgents({ scope: "active" })).entries.map(
      (entry) => entry.agent.id,
    ),
  ).toEqual(before.entries.map((entry) => entry.agent.id));
});

interface WriteObserver {
  page: Page;
  host: IsolatedHostDaemon;
  type: "schedule.update.request" | "schedule.delete.request";
  releaseUpdate?: Promise<void>;
  failFirst?: boolean;
}

async function observeWrites({ page, host, type, releaseUpdate, failFirst }: WriteObserver) {
  let writes = 0;
  await page.routeWebSocket(wsRoutePatternForPort(String(host.port)), (browser) => {
    const server = browser.connectToServer();
    browser.onMessage(async (frame) => {
      if (typeof frame === "string" && frame.includes(type)) {
        const request = JSON.parse(frame);
        if (request.message?.type === type) {
          writes += 1;
          if (writes === 1 && failFirst) {
            browser.send(
              JSON.stringify({
                type: "session",
                message: {
                  type: "schedule.delete.response",
                  payload: {
                    requestId: request.message.requestId,
                    scheduleId: request.message.scheduleId,
                    error: "simulated removal failure",
                  },
                },
              }),
            );
            return;
          }
          if (writes === 1 && releaseUpdate) {
            await releaseUpdate;
            request.message.scheduleId = "missing-heartbeat";
            server.send(JSON.stringify(request));
            return;
          }
        }
      }
      server.send(frame);
    });
  });
  return () => writes;
}

test("remove a Heartbeat only after confirmation and retry a rejected deletion", async ({
  page,
  conversation,
}) => {
  const { connection } = conversation.workspace;
  const current = await heartbeat(conversation, "Watch release notes");
  const attempts = await observeWrites({
    page,
    host: conversation.host,
    type: "schedule.delete.request",
    failFirst: true,
  });
  await openConversation(page, conversation);
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  const remove = page.getByRole("button", { name: "Remove", exact: true });
  const confirmation = page.getByRole("alertdialog");
  await pill.click();
  await expect(remove).toBeVisible({ timeout: 3000 });
  await remove.click();
  await expect(confirmation).toContainText(current.prompt);
  await confirmation.getByRole("button", { name: "Cancel" }).click();
  await expect(confirmation).toBeHidden();
  expect(attempts()).toBe(0);
  expect((await connection.schedules.scheduleList()).schedules).toMatchObject([{ id: current.id }]);
  await pill.click();
  await remove.click();
  await confirmation.getByRole("button", { name: "Remove" }).click();
  await expect(page.getByText("Could not remove Heartbeat", { exact: true })).toBeVisible({
    timeout: 5000,
  });
  await expect(page.getByText(current.id + ".json", { exact: false })).toHaveCount(0);
  expect((await connection.schedules.scheduleList()).schedules).toMatchObject([{ id: current.id }]);
  await pill.click();
  await remove.click();
  await confirmation.getByRole("button", { name: "Remove" }).click();
  await expect(pill).toBeHidden();
  await expect.poll(async () => (await connection.schedules.scheduleList()).schedules).toEqual([]);
  expect(attempts()).toBe(2);
});

test("rejected timing keeps the draft and a double click sends one update", async ({
  page,
  conversation,
}) => {
  const current = await heartbeat(conversation, "Check status");
  const release = Promise.withResolvers<void>();
  const writes = await observeWrites({
    page,
    host: conversation.host,
    type: "schedule.update.request",
    releaseUpdate: release.promise,
  });
  await openConversation(page, conversation);
  await page.getByRole("button", { name: "1 Heartbeat", exact: true }).click();
  await page.getByRole("button", { name: "Edit timing" }).click();
  const input = page.getByRole("textbox", { name: "Cron expression" });
  await input.fill("10 12 * * *");
  const save = page.getByRole("button", { name: "Save changes" });
  await save.dblclick();
  try {
    await expect(save).toBeDisabled();
  } finally {
    release.resolve();
  }
  const panel = page.getByRole("dialog");
  await expect(panel.getByRole("alert")).toContainText("Schedule not found", { timeout: 5000 });
  expect(writes()).toBe(1);
  await expect(input).toHaveValue("10 12 * * *");
  const { connection } = conversation.workspace;
  expect((await connection.schedules.scheduleList()).schedules).toMatchObject([
    { id: current.id, cadence: current.cadence },
  ]);
  await save.click();
  await expect(panel).toBeHidden();
  expect(writes()).toBe(2);
  expect((await connection.schedules.scheduleList()).schedules).toMatchObject([
    { id: current.id, cadence: { expression: "10 12 * * *" } },
  ]);
});

async function holdFirstSave(page: Page, host: IsolatedHostDaemon) {
  let release: (() => void) | undefined;
  let released = false;
  let refreshed = false;
  await page.routeWebSocket(wsRoutePatternForPort(String(host.port)), (browser) => {
    const server = browser.connectToServer();
    server.onMessage((frame) => {
      if (typeof frame === "string" && !release && frame.includes('"schedule.update.response"')) {
        release = () => {
          released = true;
          browser.send(frame);
        };
        return;
      }
      if (released && typeof frame === "string" && frame.includes('"schedule.list.response"')) {
        refreshed = true;
      }
      browser.send(frame);
    });
  });
  return {
    async waitForSave() {
      await expect.poll(() => !!release).toBe(true);
    },
    async releaseAndRefresh() {
      if (!release) throw new Error("Missing save response");
      release();
      await expect.poll(() => refreshed).toBe(true);
    },
  };
}

for (const reopen of ["another", "the same"]) {
  test(
    "a late save cannot close a new draft for " + reopen + " Heartbeat",
    async ({ page, conversation }, info) => {
      const first = await heartbeat(conversation, "First review");
      const second = await heartbeat(conversation, "Second review");
      const next = reopen === "another" ? second : first;
      const gate = await holdFirstSave(page, conversation.host);
      await openConversation(page, conversation);
      const pill = page.getByRole("button", { name: "2 Heartbeats" });
      const input = page.getByRole("textbox", { name: "Cron expression" });
      const save = page.getByRole("button", { name: "Save changes" });
      await pill.click();
      await page
        .getByText(first.prompt, { exact: true })
        .locator("..")
        .getByRole("button", { name: "Edit timing" })
        .click();
      await input.fill("25 11 * * *");
      await save.click();
      await gate.waitForSave();
      const { connection } = conversation.workspace;
      expect(
        (await connection.schedules.scheduleList()).schedules.find((row) => row.id === first.id)
          ?.cadence,
      ).toMatchObject({ expression: "25 11 * * *" });
      await page.keyboard.press("Escape");
      await expect(input).toBeHidden({ timeout: 3000 });
      await pill.click();
      await page
        .getByText(next.prompt, { exact: true })
        .locator("..")
        .getByRole("button", { name: "Edit timing" })
        .click();
      await input.fill("35 12 * * *");
      await gate.releaseAndRefresh();
      await expect(input).toHaveValue("35 12 * * *", { timeout: 3000 });
      await page.screenshot({ path: info.outputPath("draft.png"), animations: "disabled" });
      await save.click({ timeout: 3000 });
      if (reopen === "the same") {
        // The second form was opened before releaseAndRefresh published the saved timing.
        await expect(page.getByRole("alert")).toContainText("This schedule changed");
        await expect(input).toHaveValue("35 12 * * *");
        await page.getByRole("button", { name: "Review latest" }).click();
        await expect(page.getByTestId("schedule-latest")).toContainText("25 11 * * *");
        await page.screenshot({
          path: info.outputPath("heartbeat-conflict.png"),
          animations: "disabled",
        });
        await page.getByRole("button", { name: "Reapply my changes" }).click();
        await expect(input).toHaveValue("35 12 * * *");
        await save.click();
      }
      await expect(input).toBeHidden();
      expect(
        (await connection.schedules.scheduleList()).schedules.find((row) => row.id === next.id)
          ?.cadence,
      ).toMatchObject({ expression: "35 12 * * *" });
    },
  );
}

async function simulateHostOnlyZone(page: Page, host: IsolatedHostDaemon) {
  // Some browsers already know Factory. Simulate a newer host zone in the list response.
  await page.routeWebSocket(wsRoutePatternForPort(String(host.port)), (browser) => {
    const server = browser.connectToServer();
    server.onMessage((frame) => {
      if (typeof frame === "string" && frame.includes('"schedule.list.response"')) {
        browser.send(frame.replace('"Factory"', '"Host/Unknown"'));
        return;
      }
      browser.send(frame);
    });
  });
}

test.describe("non-UTC device", () => {
  test.use({ timezoneId: "America/New_York" });
  test("a host-only timezone shows the next run in UTC without hiding other Heartbeats", async ({
    page,
    conversation,
  }, info) => {
    const { workspace, agentId, host } = conversation;
    const result = await workspace.connection.schedules.scheduleCreate({
      prompt: "Host zone",
      target: { type: "agent", agentId },
      cadence: { type: "cron", expression: "15 9 * * *", timezone: "Factory" },
      runOnCreate: false,
    });
    if (!result.schedule) throw new Error(result.error ?? "Heartbeat creation failed");
    const other = await heartbeat(conversation, "Shanghai zone");
    await simulateHostOnlyZone(page, host);
    await openConversation(page, conversation);
    await page.getByRole("button", { name: "2 Heartbeats" }).click();
    const panel = page.getByRole("dialog");
    await expect(panel).toContainText("15 9 * * * · Host/Unknown", { timeout: 3000 });
    const time = panel.getByText("Host zone", { exact: true }).locator("..").locator("time");
    await expect(time).toHaveAttribute("datetime", result.schedule.nextRunAt!);
    await expect(time).toContainText("9:15 AM UTC");
    const shanghai = panel.getByText(other.prompt, { exact: true }).locator("..");
    await expect(shanghai.locator("time")).toHaveAttribute("datetime", other.nextRunAt!);
    await expect(shanghai.locator("time")).toContainText("9:15 AM");
    await page.screenshot({ path: info.outputPath("host-only-zone.png") });
  });

  test("editing a Heartbeat without an explicit zone preserves daemon UTC", async ({
    page,
    conversation,
  }) => {
    const { connection } = conversation.workspace;
    const created = await connection.schedules.scheduleCreate({
      prompt: "Default zone",
      target: { type: "agent", agentId: conversation.agentId },
      cadence: { type: "cron", expression: "15 9 * * 1-5" },
      runOnCreate: false,
    });
    expect(created.error).toBeNull();
    await openConversation(page, conversation);
    await page.getByRole("button", { name: "1 Heartbeat", exact: true }).click();
    await page.getByRole("button", { name: "Edit timing" }).click();
    await page.getByRole("textbox", { name: "Cron expression" }).fill("30 10 * * *");
    await expect(page.getByRole("dialog")).toContainText("10:30 UTC", { timeout: 2500 });
    await page.getByRole("button", { name: "Save changes" }).click();
    await expect(page.getByRole("dialog")).toBeHidden();
    expect((await connection.schedules.scheduleList()).schedules).toMatchObject([
      { id: created.schedule?.id, cadence: { expression: "30 10 * * *", timezone: "UTC" } },
    ]);
  });
});

test("a concurrent removal closes the stale editor without changing another Heartbeat", async ({
  page,
  conversation,
}) => {
  const { connection } = conversation.workspace;
  const first = await heartbeat(conversation, "Removed elsewhere");
  const second = await heartbeat(conversation, "Keep this one");
  await openConversation(page, conversation);
  await page.getByRole("button", { name: "2 Heartbeats" }).click();
  const row = page.getByText(first.prompt, { exact: true }).locator("..");
  await row.getByRole("button", { name: "Edit timing" }).click();
  const input = page.getByRole("textbox", { name: "Cron expression" });
  await input.fill("30 10 * * *");
  expect((await connection.schedules.scheduleDelete({ id: first.id })).error).toBeNull();
  await expect(input).toBeHidden({ timeout: 15000 });
  await page.getByRole("button", { name: "1 Heartbeat", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText(second.prompt);
  expect((await connection.schedules.scheduleList()).schedules).toMatchObject([
    { id: second.id, cadence: second.cadence },
  ]);
});

test("a stale removal confirmation closes if another client removes its Heartbeat", async ({
  page,
  conversation,
}) => {
  const current = await heartbeat(conversation, "Review deployment");
  await openConversation(page, conversation);
  await page.getByRole("button", { name: "1 Heartbeat", exact: true }).click();
  await page.getByRole("button", { name: "Remove", exact: true }).click();
  const confirmation = page.getByRole("alertdialog");
  await expect(confirmation).toContainText(current.prompt);
  expect(
    (await conversation.workspace.connection.schedules.scheduleDelete({ id: current.id })).error,
  ).toBeNull();
  await expect(confirmation).toBeHidden({ timeout: 15000 });
  await expect(page.getByTestId("agent-heartbeats")).toBeHidden();
});

test("only this conversation's recurring prompts and next run appear", async ({
  page,
  conversation,
}, info) => {
  const { workspace } = conversation;
  const other = await createMockIdleAgent(workspace.connection, {
    cwd: workspace.repoPath,
    workspaceId: workspace.workspaceId,
    title: "Other review",
  });
  await heartbeat({ ...conversation, agentId: other.id }, "Check the other build");
  const ordinary = await workspace.connection.schedules.scheduleCreate({
    prompt: "Start a new review",
    cadence: { type: "cron", expression: "0 12 * * *" },
    target: { type: "new-agent", config: { provider: "mock", cwd: workspace.repoPath } },
    runOnCreate: false,
  });
  expect(ordinary.schedule).toBeTruthy();
  const current = await heartbeat(conversation, "Check release blockers");
  await openConversation(page, conversation);
  await page.screenshot({ path: info.outputPath("conversation.png") });
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  await expect(pill).toBeVisible({ timeout: 5000 });
  await pill.click();
  const panel = page.getByRole("dialog");
  await expect(panel).toContainText("Check release blockers");
  await expect(panel).toContainText("15 9 * * 1-5");
  await expect(panel).toContainText("Asia/Shanghai");
  await expect(panel).toContainText("Next run");
  await expect(panel.locator("time")).toHaveAttribute("datetime", current.nextRunAt!);
  await expect(panel).not.toContainText("Check the other build");
  await expect(panel).not.toContainText("Start a new review");
  await page.screenshot({ path: info.outputPath("heartbeats.png") });
  await page.keyboard.press("Escape");
  await page.getByTestId("workspace-tab-agent_" + other.id).click();
  await pill.click();
  await expect(panel).toContainText("Check the other build");
  await expect(panel).not.toContainText("Check release blockers");
});

test("an identical target ID on another Host cannot contribute Heartbeats", async ({
  page,
  conversation,
}) => {
  const { host, workspace, agentId } = conversation;
  const other = await startIsolatedHostDaemon("other-heartbeat-host");
  try {
    const client = await connectSeedConnection({ port: other.port, projectOwnership: "host" });
    try {
      const result = await client.schedules.scheduleCreate({
        prompt: "Private to other host",
        target: { type: "agent", agentId },
        cadence: { type: "cron", expression: "15 10 * * *" },
        runOnCreate: false,
      });
      expect(result.schedule?.status).toBe("active");
      await heartbeat(conversation, "Visible here");
      await seedSavedSettingsHosts(
        page,
        [other, host].map(({ serverId, port }) => ({
          serverId,
          label: serverId,
          endpoint: "127.0.0.1:" + port,
        })),
      );
      await page.goto(buildHostAgentDetailRoute(host.serverId, agentId, workspace.workspaceId));
      await page
        .getByRole("button", { name: "1 Heartbeat", exact: true })
        .click({ timeout: 15000 });
      const panel = page.getByRole("dialog");
      await expect(panel).toContainText("Visible here");
      await expect(panel).not.toContainText("Private to other host");
    } finally {
      await client.close();
    }
  } finally {
    await other.close();
  }
});

test("an open conversation follows edits, removal and creation from another client", async ({
  page,
  conversation,
}) => {
  const { connection } = conversation.workspace;
  const { id, revision } = await heartbeat(conversation, "Watch build");
  await openConversation(page, conversation);
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  await pill.click();
  const panel = page.getByRole("dialog");
  await expect(panel).toContainText("15 9 * * 1-5");
  const updated = await connection.schedules.scheduleUpdate({
    expectedRevision: revision,
    id,
    cadence: { type: "cron", expression: "30 10 * * *" },
  });
  expect(updated.error).toBeNull();
  await expect(panel).toContainText("30 10 * * *", { timeout: 15000 });
  expect((await connection.schedules.scheduleDelete({ id })).error).toBeNull();
  await expect(pill).toBeHidden({ timeout: 15000 });
  await heartbeat(conversation, "Watch tests");
  await pill.click({ timeout: 15000 });
  await expect(panel).toContainText("Watch tests");
});

test("failed reads are visible and retry restores the conversation's Heartbeats", async ({
  page,
  conversation,
}, info) => {
  let failing = true;
  await page.routeWebSocket(wsRoutePatternForPort(String(conversation.host.port)), (browser) => {
    const server = browser.connectToServer();
    server.onMessage((frame) => {
      if (failing && typeof frame === "string" && frame.includes('"schedule.list.response"')) {
        const { message } = JSON.parse(frame);
        if (message?.type === "schedule.list.response") {
          browser.send(
            JSON.stringify({
              type: "session",
              message: {
                type: "rpc_error",
                payload: {
                  requestId: message.payload.requestId,
                  requestType: "schedule.list.request",
                  code: "schedule_request_failed",
                  error: "Read failed",
                },
              },
            }),
          );
          return;
        }
      }
      browser.send(frame);
    });
  });
  await heartbeat(conversation, "Review after recovery");
  await openConversation(page, conversation);
  const failed = page.getByRole("button", { name: "Heartbeats unavailable" });
  await expect(failed).toBeVisible();
  await failed.click();
  const panel = page.getByRole("dialog").and(page.getByTestId("agent-heartbeats-panel"));
  const error = panel.getByRole("alert");
  await expect(error).toHaveText("Could not load Heartbeats");
  await expect(error).toBeVisible();
  await page.screenshot({ path: info.outputPath("failed.png") });
  failing = false;
  await panel.getByRole("button", { name: "Retry", exact: true }).click();
  await expect(panel).toContainText("Review after recovery", { timeout: 5000 });
  await expect(error).toBeHidden();
  await expect(failed).toBeHidden();
});

test("reconnecting refreshes changes missed while offline", async ({ page, conversation }) => {
  const { host, workspace } = conversation;
  const { id, revision } = await heartbeat(conversation, "Before reconnect");
  let offline = false;
  const socket = Promise.withResolvers<import("@playwright/test").WebSocketRoute>();
  await page.routeWebSocket(wsRoutePatternForPort(String(host.port)), async (browser) => {
    if (offline) {
      await browser.close();
      return;
    }
    browser.connectToServer();
    socket.resolve(browser);
  });
  await openConversation(page, conversation);
  const pill = page.getByRole("button", { name: "1 Heartbeat", exact: true });
  await pill.click();
  await expect(page.getByRole("dialog")).toContainText("Before reconnect");
  await page.getByRole("button", { name: "Edit timing" }).click();
  const input = page.getByRole("textbox", { name: "Cron expression" });
  await input.fill("30 10 * * *");
  offline = true;
  await (await socket.promise).close({ code: 1012 });
  await expect(pill).toBeHidden();
  await expect(input).toBeHidden();
  const updated = await workspace.connection.schedules.scheduleUpdate({
    expectedRevision: revision,
    id,
    prompt: "After reconnect",
    cadence: { type: "cron", expression: "40 11 * * *" },
  });
  expect(updated.error).toBeNull();
  offline = false;
  await pill.click({ timeout: 30000 });
  await expect(page.getByRole("dialog")).toContainText("After reconnect", { timeout: 5000 });
  await page.getByRole("button", { name: "Edit timing" }).click();
  await expect(input).toHaveValue("40 11 * * *");
});

// The web create form is cron-only, but the daemon also stores rolling intervals.
async function seedRollingHeartbeat(page: Page, { host, agentId }: Conversation) {
  let seeded = false;
  const created = Promise.withResolvers<void>();
  await page.routeWebSocket(wsRoutePatternForPort(String(host.port)), (browser) => {
    const server = browser.connectToServer();
    server.onMessage((frame) => {
      if (typeof frame === "string" && frame.includes('"seed-rolling-heartbeat"')) {
        created.resolve();
        return;
      }
      browser.send(frame);
    });
    browser.onMessage(async (frame) => {
      if (!seeded && typeof frame === "string" && frame.includes('"schedule.list.request"')) {
        seeded = true;
        server.send(
          JSON.stringify({
            type: "session",
            message: {
              type: "schedule.create.request",
              requestId: "seed-rolling-heartbeat",
              target: { type: "agent", agentId },
              prompt: "Check progress",
              cadence: { type: "every", everyMs: 90 * 60_000 },
              runOnCreate: false,
            },
          }),
        );
        await created.promise;
      }
      server.send(frame);
    });
  });
}

for (const locale of ["en", "zh-CN"]) {
  test.describe(locale, () => {
    test.use({ locale, hasTouch: true });
    test("rolling interval stays intact until an explicit cron change", async ({
      page,
      conversation,
    }, info) => {
      const english = locale === "en";
      const { connection } = conversation.workspace;
      await seedRollingHeartbeat(page, conversation);
      await openConversation(page, conversation);
      const pill = page.getByRole("button", {
        name: english ? "1 Heartbeat" : "1 个心跳",
        exact: true,
      });
      await pill.tap();
      const [original] = (await connection.schedules.scheduleList()).schedules;
      expect(original.cadence).toEqual({ type: "every", everyMs: 5_400_000 });
      const panel = page.getByRole("dialog");
      const interval = english ? "Every 90 minutes" : "每90分钟";
      await expect(panel).toContainText(interval, { timeout: 3000 });
      const edit = panel.getByRole("button", { name: english ? "Edit timing" : "编辑时间" });
      await edit.tap();
      const input = page.getByRole("textbox", {
        name: english ? "Cron expression" : "Cron 表达式",
      });
      await expect(input).toHaveValue("", { timeout: 3000 });
      await expect(panel).toContainText(interval);
      const save = panel.getByRole("button", { name: english ? "Save changes" : "保存更改" });
      await expect(save).toBeDisabled();
      await page.screenshot({
        path: info.outputPath("rolling-" + locale + ".png"),
        animations: "disabled",
      });
      await panel.getByRole("button", { name: english ? "Cancel" : "取消" }).tap();
      await expect(panel).toBeHidden();
      expect((await connection.schedules.scheduleList()).schedules).toEqual([original]);
      await pill.tap();
      await edit.tap();
      await input.fill("30 10 * * *");
      await save.tap();
      await expect(panel).toBeHidden();
      expect((await connection.schedules.scheduleList()).schedules).toMatchObject([
        { id: original.id, cadence: { type: "cron", expression: "30 10 * * *" } },
      ]);
    });

    for (const width of [1280, 320]) {
      test(`localized timing and removal at ${width}px`, async ({ page, conversation }, info) => {
        await heartbeat(conversation, "Check release blockers");
        await heartbeat(conversation, "Review deployment status");
        await openConversation(page, conversation);

        await page.setViewportSize({ width, height: 720 });
        const label = locale === "en" ? "2 Heartbeats" : "2 个心跳";
        await page.getByRole("button", { name: label, exact: true }).tap({ timeout: 10000 });
        const panel = page.getByRole("dialog");
        await expect(panel).toContainText(locale === "en" ? "Next run" : "下次运行");
        await expect(panel.locator("time")).toHaveCount(2);
        await expect(panel).toBeInViewport({ ratio: 1 });
        await page.screenshot({
          path: info.outputPath(locale + "-" + width + ".png"),
          animations: "disabled",
        });
        const english = locale === "en";
        await panel
          .getByRole("button", { name: english ? "Edit timing" : "编辑时间" })
          .first()
          .tap();
        const input = page.getByRole("textbox", {
          name: english ? "Cron expression" : "Cron 表达式",
        });
        await expect(input).toHaveValue("15 9 * * 1-5", { timeout: 3000 });
        await expect(panel).toContainText(english ? "Edit Heartbeat" : "编辑心跳", {
          timeout: 3000,
        });
        await expect(panel).toContainText(english ? "Custom cron" : "自定义 Cron");
        const save = panel.getByRole("button", { name: english ? "Save changes" : "保存更改" });
        await expect(save).toBeInViewport({ ratio: 1 });
        await page.screenshot({
          path: info.outputPath(locale + "-" + width + "-edit.png"),
          animations: "disabled",
        });
        await input.fill("45 10 * * *");
        await save.tap();
        await expect(panel).toBeHidden();
        await page.getByRole("button", { name: label, exact: true }).tap();
        const remove = english ? "Remove" : "移除";
        await expect(panel).toContainText("45 10 * * *");
        await panel.getByRole("button", { name: remove }).first().tap();
        const confirmation = page.getByRole("alertdialog");
        await expect(confirmation.getByRole("button", { name: remove })).toBeInViewport({
          ratio: 1,
        });
        await page.screenshot({
          path: info.outputPath(locale + "-" + width + "-remove.png"),
          animations: "disabled",
        });
        await confirmation.getByRole("button", { name: remove }).tap();
        await expect(confirmation).toBeHidden();
        await expect
          .poll(
            async () =>
              (await conversation.workspace.connection.schedules.scheduleList()).schedules.length,
          )
          .toBe(1);
      });
    }
  });
}

for (const width of [1280, 360]) {
  test(`deliver and stop the selected Agent's Heartbeat at ${width}px`, async ({
    page,
    conversation,
  }, info) => {
    await page.setViewportSize({ width, height: 800 });
    const { connection, workspaceId } = conversation.workspace;
    const { agentId } = conversation;
    const beat = await heartbeat(conversation, "Check release blockers");
    await openConversation(page, conversation);
    await page.getByTestId("agent-heartbeats").click();
    const panel = page.getByRole("dialog");
    await expect(panel).toContainText(beat.prompt);
    const pause = panel.getByRole("button", { name: "Pause", exact: true });
    await page.screenshot({
      path: info.outputPath(`heartbeat-${width}.png`),
      animations: "disabled",
    });
    await expect(pause).toBeInViewport({ ratio: 1, timeout: 3000 });
    await pause.click();
    const read = async () => (await connection.schedules.scheduleInspect({ id: beat.id })).schedule;
    await expect.poll(async () => (await read())?.status).toBe("paused");
    await expect(panel.locator("time")).toHaveCount(0);
    await panel.getByRole("button", { name: "Resume", exact: true }).click();
    await expect.poll(async () => (await read())?.status).toBe("active");
    const run = panel.getByRole("button", { name: "Run now", exact: true });
    await expect(run).toBeInViewport({ ratio: 1 });
    await run.click();
    await expect(panel.getByRole("button", { name: "Running…" })).toBeDisabled();
    await expect
      .poll(async () => (await read())?.runs, { timeout: 25000 })
      .toMatchObject([{ agentId, workspaceId, status: "succeeded" }]);
    await expect(panel.getByRole("status")).toHaveText("Run finished");
    await panel.getByRole("button", { name: "Remove", exact: true }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
    await expect
      .poll(async () => (await connection.schedules.scheduleList()).schedules)
      .toEqual([]);
    await expect(page.getByTestId("agent-heartbeats")).toHaveCount(0);
    expect(
      (await connection.agent.fetchAgents({ scope: "active" })).entries.map(
        (entry) => entry.agent.id,
      ),
    ).toEqual([agentId]);
  });
}

test("a busy Heartbeat leaves the manual turn alone and recovers on explicit retry", async ({
  page,
  conversation,
}) => {
  const { connection } = conversation.workspace;
  const { agentId } = conversation;
  const beat = await heartbeat(conversation, "Review the new results");
  await openConversation(page, conversation);
  await page.getByTestId("agent-heartbeats").click();
  const panel = page.getByRole("dialog");
  const run = panel.getByRole("button", { name: "Run now", exact: true });
  await expect(run).toBeVisible();
  await connection.agent.sendAgentMessage(agentId, "Finish the user request first");
  await run.click();
  await expect(panel.getByRole("alert")).toContainText("Check the conversation");
  expect(
    (await connection.schedules.scheduleInspect({ id: beat.id })).schedule?.runs,
  ).toMatchObject([{ status: "failed" }]);
  expect((await connection.agent.waitForFinish(agentId, 20000)).status).toBe("idle");
  await run.click();
  await expect(panel.getByRole("status")).toHaveText("Run finished", { timeout: 25000 });
  expect(
    (await connection.schedules.scheduleInspect({ id: beat.id })).schedule?.runs,
  ).toMatchObject([{ status: "failed" }, { agentId, status: "succeeded" }]);
});
