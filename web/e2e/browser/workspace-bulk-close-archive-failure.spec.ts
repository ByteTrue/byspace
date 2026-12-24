import { mkdir } from "node:fs/promises";
import path from "node:path";
import { expect, type Page } from "@playwright/test";
import { z } from "zod";
import { test } from "../support/fixtures";
import {
  closeWorkspaceAgentTab,
  createMockIdleAgent,
  expectWorkspaceTabHidden,
  expectWorkspaceTabVisible,
  openSessions,
  resetSeededPageState,
} from "../support/helpers/archive-tab";
import {
  breakAgentRecordWrite,
  expectArchivedAtOrAfter,
  fetchArchivedAt,
  requireTestHome,
  type BrokenAgentRecordWrite,
} from "../support/helpers/archive-failure";
import { clickNewChat } from "../support/helpers/launcher";
import { expectSubagentRowVisible, openSubagentsTrack } from "../support/helpers/subagents";
import { openAgentRoute } from "../support/helpers/mock-agent";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";

async function openTabs(
  page: Page,
  input: {
    workspaceId: string;
    agentIds: string[];
  },
): Promise<void> {
  await resetSeededPageState(page);
  for (const agentId of input.agentIds) {
    await openAgentRoute(page, { workspaceId: input.workspaceId, agentId });
    await expectWorkspaceTabVisible(page, agentId);
  }
}

async function openDraftTab(page: Page): Promise<void> {
  await clickNewChat(page);
  const draftTabs = page.locator('[data-testid^="workspace-tab-draft_"]').filter({ visible: true });
  await expect(draftTabs).toHaveCount(1);
}

async function closeOtherTabsFrom(
  page: Page,
  agentId: string,
  expectedAgents: number,
): Promise<number> {
  const tab = page.getByTestId(`workspace-tab-agent_${agentId}`).filter({ visible: true }).first();
  await expect(tab).toBeVisible({ timeout: 30_000 });
  await tab.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Close other tabs" }).click();
  const confirm = page.getByTestId("confirm-dialog");
  await expect(confirm).toContainText(`This will archive ${expectedAgents} agent(s)`);
  const startedAt = Date.now();
  await page.getByTestId("confirm-dialog-confirm").click();
  return startedAt;
}

async function expectSafeBulkCloseFailureToast(page: Page, expectedText: string): Promise<void> {
  const toast = page.getByTestId("workspace-bulk-close-failure-toast");
  await expect(toast).toBeVisible({ timeout: 30_000 });
  await expect(toast).toContainText("Couldn't close 1 agent tab");
  await expect(toast).toContainText(expectedText);
  await expect(toast.getByRole("button", { name: "Retry" })).toBeVisible();
  const home = requireTestHome();
  await expect(toast).not.toContainText(home);
  await expect(toast).not.toContainText("blocked");
  await expect(toast).not.toContainText("save archived agent");
}

type WebSocketMessage = string | Buffer;

const closeRequest = z.object({
  type: z.literal("session"),
  message: z.object({ type: z.literal("close_items_request"), requestId: z.string() }),
});

function readFrame(message: WebSocketMessage): unknown {
  return typeof message === "string" ? JSON.parse(message) : null;
}

interface RejectedCloseItemsRequest {
  waitForRejection: () => Promise<void>;
}

async function rejectNextCloseItemsRequest(page: Page): Promise<RejectedCloseItemsRequest> {
  let rejectNextCloseItems = true;
  const rejection = Promise.withResolvers<void>();

  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message: WebSocketMessage) => {
      const request = closeRequest.safeParse(readFrame(message));
      if (request.success && rejectNextCloseItems) {
        rejectNextCloseItems = false;
        ws.send(
          JSON.stringify({
            type: "session",
            message: {
              type: "rpc_error",
              payload: {
                requestId: request.data.message.requestId,
                requestType: "close_items_request",
                error: "Bulk close rejected for test",
                code: "archive_rejected",
              },
            },
          }),
        );
        rejection.resolve();
        return;
      }
      server.send(message);
    });
    server.onMessage((message: WebSocketMessage) => ws.send(message));
  });

  return { waitForRejection: () => rejection.promise };
}

interface HeldCloseItemsRequest {
  holdNext: () => void;
  waitForRequest: () => Promise<void>;
  release: () => void;
  requestCount: () => number;
}

async function holdNextCloseItemsRequest(page: Page): Promise<HeldCloseItemsRequest> {
  let shouldHold = false;
  let forward: (() => void) | undefined;
  const requestSeen = Promise.withResolvers<void>();
  let requests = 0;

  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message: WebSocketMessage) => {
      if (closeRequest.safeParse(readFrame(message)).success) {
        requests += 1;
        if (shouldHold) {
          shouldHold = false;
          forward = () => server.send(message);
          requestSeen.resolve();
          return;
        }
      }
      server.send(message);
    });
    server.onMessage((message: WebSocketMessage) => ws.send(message));
  });

  return {
    holdNext() {
      shouldHold = true;
    },
    waitForRequest: () => requestSeen.promise,
    release() {
      forward?.();
      forward = undefined;
    },
    requestCount: () => requests,
  };
}

async function seedBulkCloseWorkspace(repoPrefix: string): Promise<{
  workspace: SeededWorkspace;
  anchor: Awaited<ReturnType<typeof createMockIdleAgent>>;
  failing: Awaited<ReturnType<typeof createMockIdleAgent>>;
  failingCwd: string;
}> {
  const workspace = await seedWorkspace({ repoPrefix });
  const anchor = await createMockIdleAgent(workspace.connection, {
    cwd: workspace.repoPath,
    workspaceId: workspace.workspaceId,
    title: "Bulk close anchor",
  });
  const failingCwd = path.join(workspace.repoPath, "bulk-close-failing-cwd");
  await mkdir(failingCwd, { recursive: true });
  const failing = await createMockIdleAgent(workspace.connection, {
    cwd: failingCwd,
    workspaceId: workspace.workspaceId,
    title: "Bulk close failing",
  });
  return { workspace, anchor, failing, failingCwd };
}

test.describe("Workspace bulk close archive failures", () => {
  test("keeps tabs for agents omitted from close_items_response and retries after repair", async ({
    page,
  }) => {
    test.setTimeout(180_000);
    const workspace = await seedWorkspace({ repoPrefix: "workspace-bulk-close-omitted-" });
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    try {
      const anchor = await createMockIdleAgent(workspace.connection, {
        cwd: workspace.repoPath,
        workspaceId: workspace.workspaceId,
        title: "Bulk close anchor",
      });
      const archived = await createMockIdleAgent(workspace.connection, {
        cwd: workspace.repoPath,
        workspaceId: workspace.workspaceId,
        title: "Bulk close archived",
      });
      const failingCwd = path.join(workspace.repoPath, "bulk-close-failing-cwd");
      await mkdir(failingCwd, { recursive: true });
      const failing = await createMockIdleAgent(workspace.connection, {
        cwd: failingCwd,
        workspaceId: workspace.workspaceId,
        title: "Bulk close failing",
      });

      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, archived.id, failing.id],
      });
      await openDraftTab(page);
      const draftTabs = page
        .locator('[data-testid^="workspace-tab-draft_"]')
        .filter({ visible: true });

      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });
      const closeStartedAt = await closeOtherTabsFrom(page, anchor.id, 2);

      await expect(draftTabs).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${archived.id}`).filter({ visible: true }),
      ).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${failing.id}`).filter({ visible: true }),
      ).toBeVisible({ timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${anchor.id}`).filter({ visible: true }),
      ).toBeVisible();
      await expectSafeBulkCloseFailureToast(
        page,
        "The host couldn't archive these agents. Their tabs are still open.",
      );
      await expectArchivedAtOrAfter(workspace.connection, archived.id, closeStartedAt);
      expect(await fetchArchivedAt(workspace.connection, failing.id)).toBeNull();

      await brokenWrite.repair();
      const retryStartedAt = Date.now();
      await page
        .getByTestId("workspace-bulk-close-failure-toast")
        .getByRole("button", { name: "Retry" })
        .click();
      await expect(page.getByTestId("workspace-bulk-close-failure-toast")).toHaveCount(0, {
        timeout: 30_000,
      });
      await expect(
        page.getByTestId(`workspace-tab-agent_${failing.id}`).filter({ visible: true }),
      ).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${anchor.id}`).filter({ visible: true }),
      ).toBeVisible();
      await expectArchivedAtOrAfter(workspace.connection, failing.id, retryStartedAt);
    } finally {
      await brokenWrite?.repair();
      await workspace.cleanup();
    }
  });

  test("keeps tabs when close_items_request is rejected and retries through the daemon", async ({
    page,
  }) => {
    test.setTimeout(180_000);
    const workspace = await seedWorkspace({ repoPrefix: "workspace-bulk-close-rejected-" });
    try {
      const anchor = await createMockIdleAgent(workspace.connection, {
        cwd: workspace.repoPath,
        workspaceId: workspace.workspaceId,
        title: "Rejected anchor",
      });
      const kept = await createMockIdleAgent(workspace.connection, {
        cwd: workspace.repoPath,
        workspaceId: workspace.workspaceId,
        title: "Rejected kept",
      });
      const rejection = await rejectNextCloseItemsRequest(page);

      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, kept.id],
      });
      await openDraftTab(page);
      const draftTabs = page
        .locator('[data-testid^="workspace-tab-draft_"]')
        .filter({ visible: true });

      await closeOtherTabsFrom(page, anchor.id, 1);
      await rejection.waitForRejection();

      await expect(draftTabs).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${kept.id}`).filter({ visible: true }),
      ).toBeVisible({ timeout: 30_000 });
      await expectSafeBulkCloseFailureToast(
        page,
        "Something went wrong while archiving on the host.",
      );
      await expect(page.getByTestId("workspace-bulk-close-failure-toast")).not.toContainText(
        "Bulk close rejected for test",
      );
      expect(await fetchArchivedAt(workspace.connection, kept.id)).toBeNull();

      const retryStartedAt = Date.now();
      await page
        .getByTestId("workspace-bulk-close-failure-toast")
        .getByRole("button", { name: "Retry" })
        .click();
      await expect(page.getByTestId("workspace-bulk-close-failure-toast")).toHaveCount(0, {
        timeout: 30_000,
      });
      await expect(
        page.getByTestId(`workspace-tab-agent_${kept.id}`).filter({ visible: true }),
      ).toHaveCount(0, { timeout: 30_000 });
      await expectArchivedAtOrAfter(workspace.connection, kept.id, retryStartedAt);
      await expect(
        page.getByTestId(`workspace-tab-agent_${anchor.id}`).filter({ visible: true }),
      ).toBeVisible();
    } finally {
      await workspace.cleanup();
    }
  });

  test("keeps the displayed failure toast when an unrelated bulk close succeeds", async ({
    page,
  }) => {
    test.setTimeout(180_000);
    const { workspace, anchor, failing, failingCwd } = await seedBulkCloseWorkspace(
      "workspace-bulk-close-unrelated-",
    );
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    try {
      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, failing.id],
      });
      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });

      await closeOtherTabsFrom(page, anchor.id, 1);
      await expectSafeBulkCloseFailureToast(
        page,
        "The host couldn't archive these agents. Their tabs are still open.",
      );
      const toast = page.getByTestId("workspace-bulk-close-failure-toast");

      await closeOtherTabsFrom(page, failing.id, 1);
      await expect(
        page.getByTestId(`workspace-tab-agent_${anchor.id}`).filter({ visible: true }),
      ).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${failing.id}`).filter({ visible: true }),
      ).toBeVisible();
      await expect(toast).toBeVisible();
      await expect(toast).toContainText("Couldn't close 1 agent tab");
      expect(await fetchArchivedAt(workspace.connection, anchor.id)).not.toBeNull();
      expect(await fetchArchivedAt(workspace.connection, failing.id)).toBeNull();

      await brokenWrite.repair();
      const retryStartedAt = Date.now();
      await toast.getByRole("button", { name: "Retry" }).click();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${failing.id}`).filter({ visible: true }),
      ).toHaveCount(0, { timeout: 30_000 });
      await expectArchivedAtOrAfter(workspace.connection, failing.id, retryStartedAt);
    } finally {
      await brokenWrite?.repair();
      await workspace.cleanup();
    }
  });

  test("marks tabs pending and ignores a duplicate bulk close while close_items is in flight", async ({
    page,
  }) => {
    test.setTimeout(180_000);
    const { workspace, anchor, failing } = await seedBulkCloseWorkspace(
      "workspace-bulk-close-pending-",
    );
    let held: HeldCloseItemsRequest | null = null;
    try {
      held = await holdNextCloseItemsRequest(page);
      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, failing.id],
      });
      held.holdNext();

      const closeStartedAt = await closeOtherTabsFrom(page, anchor.id, 1);
      await held.waitForRequest();

      const failingClose = page
        .getByTestId(`workspace-agent-close-${failing.id}`)
        .filter({ visible: true })
        .first();
      await expect(failingClose).toBeVisible({ timeout: 30_000 });
      await expect(failingClose).toBeDisabled();
      await expect(failingClose.locator('[data-slot="spinner"]')).toBeVisible();

      const anchorTab = page
        .getByTestId(`workspace-tab-agent_${anchor.id}`)
        .filter({ visible: true })
        .first();
      await anchorTab.click({ button: "right" });
      await page.getByRole("menuitem", { name: "Close other tabs" }).click();
      await expect(page.getByTestId("confirm-dialog")).toHaveCount(0, { timeout: 2_000 });
      expect(held.requestCount()).toBe(1);

      held.release();
      await expectWorkspaceTabHidden(page, failing.id);
      await expectWorkspaceTabVisible(page, anchor.id);
      await expect(page.getByTestId("workspace-bulk-close-failure-toast")).toHaveCount(0);
      await expectArchivedAtOrAfter(workspace.connection, failing.id, closeStartedAt);
    } finally {
      held?.release();
      await workspace.cleanup();
    }
  });

  test("keeps Retry visible and disabled while a retry is pending", async ({ page }) => {
    test.setTimeout(180_000);
    const { workspace, anchor, failing, failingCwd } = await seedBulkCloseWorkspace(
      "workspace-bulk-close-retry-pending-",
    );
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    let held: HeldCloseItemsRequest | null = null;
    try {
      held = await holdNextCloseItemsRequest(page);
      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, failing.id],
      });
      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });

      await closeOtherTabsFrom(page, anchor.id, 1);
      await expectSafeBulkCloseFailureToast(
        page,
        "The host couldn't archive these agents. Their tabs are still open.",
      );
      await brokenWrite.repair();
      brokenWrite = null;

      held.holdNext();
      const requestsBeforeRetry = held.requestCount();
      const toast = page.getByTestId("workspace-bulk-close-failure-toast");
      const retryStartedAt = Date.now();
      await toast.getByRole("button", { name: "Retry" }).click();
      await held.waitForRequest();

      await expect(toast).toBeVisible();
      await expect(toast).toContainText("Couldn't close 1 agent tab");
      const retryButton = toast.getByRole("button", { name: "Retry" });
      await expect(retryButton).toBeDisabled();
      await expect(toast.locator('[data-slot="spinner"]')).toBeVisible();

      held.release();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      await expectWorkspaceTabHidden(page, failing.id);
      await expectArchivedAtOrAfter(workspace.connection, failing.id, retryStartedAt);
      expect(held.requestCount()).toBe(requestsBeforeRetry + 1);
    } finally {
      held?.release();
      await brokenWrite?.repair();
      await workspace.cleanup();
    }
  });

  test("does not send another archive after the failed tab was closed", async ({ page }) => {
    test.setTimeout(180_000);
    const { workspace, anchor, failing, failingCwd } = await seedBulkCloseWorkspace(
      "workspace-bulk-close-closed-tab-",
    );
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    let spy: HeldCloseItemsRequest | null = null;
    try {
      spy = await holdNextCloseItemsRequest(page);
      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, failing.id],
      });
      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });

      await closeOtherTabsFrom(page, anchor.id, 1);
      const toast = page.getByTestId("workspace-bulk-close-failure-toast");
      await expect(toast).toBeVisible({ timeout: 30_000 });

      await brokenWrite.repair();
      brokenWrite = null;
      const closeStartedAt = Date.now();
      await closeWorkspaceAgentTab(page, failing.id);
      await expectArchivedAtOrAfter(workspace.connection, failing.id, closeStartedAt);
      await expect(toast).toBeVisible();
      // A duplicate would stay pending behind the gate, so dismissal is the barrier.
      const requestsBeforeRetry = spy.requestCount();
      spy.holdNext();

      await toast.getByRole("button", { name: "Retry" }).click();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      expect(spy.requestCount()).toBe(requestsBeforeRetry);
    } finally {
      spy?.release();
      await brokenWrite?.repair();
      await workspace.cleanup();
    }
  });

  test("closes a failed tab layout-only when its agent becomes a subagent", async ({ page }) => {
    test.setTimeout(180_000);
    const { workspace, anchor, failing, failingCwd } = await seedBulkCloseWorkspace(
      "workspace-bulk-close-layout-only-",
    );
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    try {
      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, failing.id],
      });
      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });

      await closeOtherTabsFrom(page, anchor.id, 1);
      const toast = page.getByTestId("workspace-bulk-close-failure-toast");
      await expect(toast).toBeVisible({ timeout: 30_000 });
      expect(await fetchArchivedAt(workspace.connection, failing.id)).toBeNull();
      await brokenWrite.repair();
      brokenWrite = null;

      await workspace.connection.updateAgent(failing.id, {
        labels: { "byspace.parent-agent-id": anchor.id },
      });
      await page
        .getByTestId(`workspace-tab-agent_${anchor.id}`)
        .filter({ visible: true })
        .first()
        .click();
      await openSubagentsTrack(page);
      await expectSubagentRowVisible(page, failing.id);
      await expectWorkspaceTabVisible(page, failing.id);

      // The retry has switched to a label write. A real write failure must
      // keep the child in the layout, not just leave its record unarchived.
      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });
      await toast.getByRole("button", { name: "Retry" }).click();
      await expectSafeBulkCloseFailureToast(page, "Failed to close agent");
      await expectWorkspaceTabVisible(page, failing.id);
      expect(await fetchArchivedAt(workspace.connection, failing.id)).toBeNull();
      await brokenWrite.repair();
      brokenWrite = null;

      await toast.getByRole("button", { name: "Retry" }).click();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${failing.id}`).filter({ visible: true }),
      ).toHaveCount(0, { timeout: 30_000 });
      await expect(
        page.getByTestId(`workspace-tab-agent_${anchor.id}`).filter({ visible: true }),
      ).toBeVisible();
      expect(await fetchArchivedAt(workspace.connection, failing.id)).toBeNull();
    } finally {
      await brokenWrite?.repair();
      await workspace.cleanup();
    }
  });

  test("ignores a late failure after History covers the workspace and the user returns", async ({
    page,
  }) => {
    test.setTimeout(180_000);
    const { workspace, anchor, failing, failingCwd } =
      await seedBulkCloseWorkspace("bulk-close-covered-");
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    let gate: HeldCloseItemsRequest | null = null;
    try {
      gate = await holdNextCloseItemsRequest(page);
      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, failing.id],
      });
      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });
      gate.holdNext();
      await closeOtherTabsFrom(page, anchor.id, 1);
      await gate.waitForRequest();
      await openSessions(page);
      await page.goBack();
      await expectWorkspaceTabVisible(page, failing.id);
      const close = page
        .getByTestId(`workspace-agent-close-${failing.id}`)
        .filter({ visible: true })
        .first();
      await expect(close).toBeDisabled();
      gate.release();
      await expect(close).toBeEnabled();
      await expect(page.getByTestId("workspace-bulk-close-failure-toast")).toHaveCount(0);
      expect(await fetchArchivedAt(workspace.connection, failing.id)).toBeNull();
      await brokenWrite.repair();
      brokenWrite = null;
      const startedAt = await closeOtherTabsFrom(page, anchor.id, 1);
      await expectWorkspaceTabHidden(page, failing.id);
      await expectArchivedAtOrAfter(workspace.connection, failing.id, startedAt);
      expect(gate.requestCount()).toBe(2);
    } finally {
      gate?.release();
      await brokenWrite?.repair();
      await workspace.cleanup();
    }
  });

  test("dismisses the workspace failure toast when leaving the workspace", async ({ page }) => {
    test.setTimeout(180_000);
    const { workspace, anchor, failing, failingCwd } = await seedBulkCloseWorkspace(
      "workspace-bulk-close-navigation-",
    );
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    try {
      await openTabs(page, {
        workspaceId: workspace.workspaceId,
        agentIds: [anchor.id, failing.id],
      });
      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: failingCwd,
        agentId: failing.id,
      });

      await closeOtherTabsFrom(page, anchor.id, 1);
      await expect(page.getByTestId("workspace-bulk-close-failure-toast")).toBeVisible({
        timeout: 30_000,
      });

      await openSessions(page);
      await expect(page.getByTestId("workspace-bulk-close-failure-toast")).toHaveCount(0, {
        timeout: 5_000,
      });
    } finally {
      await brokenWrite?.repair();
      await workspace.cleanup();
    }
  });
});
