import { mkdir, rename, rm, rmdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, type Page } from "@playwright/test";
import { test } from "../support/fixtures";
import {
  createMockIdleAgent,
  expectWorkspaceTabVisible,
  resetSeededPageState,
} from "../support/helpers/archive-tab";
import { clickNewChat } from "../support/helpers/launcher";
import { openAgentRoute } from "../support/helpers/mock-agent";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";

interface BrokenAgentRecordWrite {
  repair(): Promise<void>;
}

function projectDirNameFromCwd(cwd: string): string {
  const trimmed = cwd.replace(/[\\/]+$/u, "");
  if (!trimmed) {
    return "root";
  }
  const parts = trimmed.split(/[/\\:]+/u).filter(Boolean);
  return parts.length === 0 ? "root" : parts.join("-");
}

async function breakAgentRecordWrite(input: {
  home: string;
  cwd: string;
  agentId: string;
}): Promise<BrokenAgentRecordWrite> {
  const projectDir = path.join(input.home, "agents", projectDirNameFromCwd(input.cwd));
  const recordPath = path.join(projectDir, `${input.agentId}.json`);
  const relocatedRecordPath = path.join(input.home, "agents", `${input.agentId}.json`);
  await rename(recordPath, relocatedRecordPath);
  await rmdir(projectDir);
  await writeFile(projectDir, "blocked", "utf8");
  let repaired = false;
  return {
    async repair() {
      if (repaired) {
        return;
      }
      repaired = true;
      await rm(projectDir, { force: true });
      await mkdir(projectDir, { recursive: true });
      await rename(relocatedRecordPath, recordPath);
    },
  };
}

function requireTestHome(): string {
  const home = process.env.E2E_BYSPACE_HOME;
  if (!home) {
    throw new Error("E2E_BYSPACE_HOME is not set - expected from the Playwright worker fixture.");
  }
  return home;
}

async function archivedAt(
  connection: SeededWorkspace["connection"],
  agentId: string,
): Promise<string | null> {
  const result = await connection.fetchAgent({ agentId });
  return result?.agent.archivedAt ?? null;
}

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
): Promise<void> {
  const tab = page.getByTestId(`workspace-tab-agent_${agentId}`).filter({ visible: true }).first();
  await expect(tab).toBeVisible({ timeout: 30_000 });
  await tab.click({ button: "right" });
  await page.getByRole("menuitem", { name: "Close other tabs" }).click();
  const confirm = page.getByTestId("confirm-dialog");
  await expect(confirm).toContainText(`This will archive ${expectedAgents} agent(s)`);
  await page.getByTestId("confirm-dialog-confirm").click();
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
    ws.onMessage((message) => {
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
    server.onMessage((message) => ws.send(message));
  });

  return { waitForRejection: () => rejection };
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
      await closeOtherTabsFrom(page, anchor.id, 2);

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
      await expect
        .poll(() => archivedAt(workspace.connection, archived.id), { timeout: 30_000 })
        .toEqual(expect.any(String));
      await expect.poll(() => archivedAt(workspace.connection, failing.id)).toBeNull();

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
      await expect
        .poll(
          async () => {
            const value = await archivedAt(workspace.connection, failing.id);
            return value === null ? Number.NaN : Date.parse(value);
          },
          { timeout: 30_000 },
        )
        .toBeGreaterThanOrEqual(retryStartedAt);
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
      expect(await archivedAt(workspace.connection, kept.id)).toBeNull();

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
      await expect
        .poll(() => archivedAt(workspace.connection, kept.id), { timeout: 30_000 })
        .toEqual(expect.any(String));
      await expect(
        page.getByTestId(`workspace-tab-agent_${anchor.id}`).filter({ visible: true }),
      ).toBeVisible();
    } finally {
      await workspace.cleanup();
    }
  });
});
