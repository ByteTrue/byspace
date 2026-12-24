import { mkdir } from "node:fs/promises";
import path from "node:path";
import { expect, type Page } from "@playwright/test";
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

interface CloseItemsRequestIdentity {
  requestId: string;
}

function parseCloseItemsRequest(message: string | Buffer): CloseItemsRequestIdentity | null {
  const raw = typeof message === "string" ? message : message.toString("utf8");
  try {
    const envelope = JSON.parse(raw) as {
      type?: unknown;
      message?: { type?: unknown; requestId?: unknown };
    };
    if (
      envelope.type === "session" &&
      envelope.message?.type === "close_items_request" &&
      typeof envelope.message.requestId === "string"
    ) {
      return { requestId: envelope.message.requestId };
    }
    return null;
  } catch {
    return null;
  }
}

type WebSocketMessage = string | Buffer;

interface RejectedCloseItemsRequest {
  waitForRejection: () => Promise<void>;
}

async function rejectNextCloseItemsRequest(page: Page): Promise<RejectedCloseItemsRequest> {
  let rejectNextCloseItems = true;
  let resolveRejection: (() => void) | undefined;
  const rejection = new Promise<void>((resolve) => {
    resolveRejection = resolve;
  });

  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message: WebSocketMessage) => {
      const request = parseCloseItemsRequest(message);
      if (request && rejectNextCloseItems) {
        rejectNextCloseItems = false;
        ws.send(
          JSON.stringify({
            type: "session",
            message: {
              type: "rpc_error",
              payload: {
                requestId: request.requestId,
                requestType: "close_items_request",
                error: "Bulk close rejected for test",
                code: "archive_rejected",
              },
            },
          }),
        );
        resolveRejection?.();
        return;
      }
      server.send(message);
    });
    server.onMessage((message: WebSocketMessage) => ws.send(message));
  });

  return { waitForRejection: () => rejection };
}

interface HeldCloseItemsRequest {
  holdNext: () => void;
  waitForRequest: () => Promise<CloseItemsRequestIdentity>;
  release: () => void;
  requestCount: () => number;
}

async function holdNextCloseItemsRequest(page: Page): Promise<HeldCloseItemsRequest> {
  let shouldHold = false;
  let heldMessage: WebSocketMessage | undefined;
  let sendToServer: ((message: WebSocketMessage) => void) | undefined;
  let resolveRequest: ((request: CloseItemsRequestIdentity) => void) | undefined;
  const requestSeen = new Promise<CloseItemsRequestIdentity>((resolve) => {
    resolveRequest = resolve;
  });
  let requests = 0;

  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    sendToServer = (message) => server.send(message);
    ws.onMessage((message: WebSocketMessage) => {
      const request = parseCloseItemsRequest(message);
      if (request) {
        requests += 1;
        if (shouldHold) {
          shouldHold = false;
          heldMessage = message;
          resolveRequest?.(request);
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
    waitForRequest: () => requestSeen,
    release() {
      if (heldMessage === undefined || !sendToServer) {
        return;
      }
      const message = heldMessage;
      heldMessage = undefined;
      sendToServer(message);
    },
    requestCount: () => requests,
  };
}

interface CloseItemsRequestSpy {
  requestCount: () => number;
}

async function spyCloseItemsRequests(page: Page): Promise<CloseItemsRequestSpy> {
  let requests = 0;
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message: WebSocketMessage) => {
      if (parseCloseItemsRequest(message)) {
        requests += 1;
      }
      server.send(message);
    });
    server.onMessage((message: WebSocketMessage) => ws.send(message));
  });
  return { requestCount: () => requests };
}

interface AgentParentUpdateWatcher {
  waitForParentUpdate: () => Promise<void>;
}

async function watchAgentParentUpdate(
  page: Page,
  input: { agentId: string; parentId: string },
): Promise<AgentParentUpdateWatcher> {
  let resolveUpdate: (() => void) | undefined;
  const seen = new Promise<void>((resolve) => {
    resolveUpdate = resolve;
  });
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message: WebSocketMessage) => server.send(message));
    server.onMessage((message: WebSocketMessage) => {
      const raw = typeof message === "string" ? message : message.toString("utf8");
      try {
        const envelope = JSON.parse(raw) as {
          type?: unknown;
          message?: {
            type?: unknown;
            payload?: {
              kind?: unknown;
              agent?: { id?: unknown; labels?: Record<string, unknown> };
            };
          };
        };
        const agent = envelope.message?.payload?.agent;
        if (
          envelope.type === "session" &&
          envelope.message?.type === "agent_update" &&
          envelope.message.payload?.kind === "upsert" &&
          agent?.id === input.agentId &&
          agent.labels?.["byspace.parent-agent-id"] === input.parentId
        ) {
          resolveUpdate?.();
        }
      } catch {
        // Non-JSON frames are not agent updates.
      }
      ws.send(message);
    });
  });
  return { waitForParentUpdate: () => seen };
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
    let spy: CloseItemsRequestSpy | null = null;
    try {
      spy = await spyCloseItemsRequests(page);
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
      const requestsBeforeRetry = spy.requestCount();

      await toast.getByRole("button", { name: "Retry" }).click();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      await page.waitForTimeout(250);
      expect(spy.requestCount()).toBe(requestsBeforeRetry);
    } finally {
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
      const parentUpdate = await watchAgentParentUpdate(page, {
        agentId: failing.id,
        parentId: anchor.id,
      });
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
      await parentUpdate.waitForParentUpdate();
      await expect(
        page.getByTestId(`workspace-tab-agent_${failing.id}`).filter({ visible: true }),
      ).toBeVisible();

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
