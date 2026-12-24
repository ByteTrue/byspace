import { mkdir, rename, rm, rmdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, type Page } from "@playwright/test";
import { test } from "../support/fixtures";
import {
  closeWorkspaceAgentTab,
  expectSessionRowArchived,
  expectSessionRowNotArchived,
  expectWorkspaceTabHidden,
  expectWorkspaceTabVisible,
  openSessions,
  resetSeededPageState,
} from "../support/helpers/archive-tab";
import { composerLocator } from "../support/helpers/composer";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { getServerId } from "../support/helpers/server-id";

function projectDirNameFromCwd(cwd: string): string {
  const trimmed = cwd.replace(/[\\/]+$/u, "");
  if (!trimmed) {
    return "root";
  }
  const parts = trimmed.split(/[/\\:]+/u).filter(Boolean);
  return parts.length === 0 ? "root" : parts.join("-");
}

interface BrokenAgentRecordWrite {
  repair(): Promise<void>;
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

type SeedConnection = Awaited<ReturnType<typeof seedMockAgentWorkspace>>["connection"];

async function fetchArchivedAt(
  connection: SeedConnection,
  agentId: string,
): Promise<string | null> {
  const result = await connection.fetchAgent({ agentId });
  return result?.agent.archivedAt ?? null;
}

async function expectArchivedAtOrAfter(
  connection: SeedConnection,
  agentId: string,
  earliest: number,
): Promise<void> {
  let archivedAtMs = Number.NaN;
  await expect
    .poll(
      async () => {
        const archivedAt = await fetchArchivedAt(connection, agentId);
        archivedAtMs = archivedAt === null ? Number.NaN : Date.parse(archivedAt);
        return archivedAtMs;
      },
      { timeout: 30_000 },
    )
    .toBeGreaterThanOrEqual(earliest);
  expect(Number.isNaN(archivedAtMs)).toBe(false);
  expect(archivedAtMs).toBeLessThanOrEqual(Date.now());
}

async function expectArchiveFailureToast(page: Page) {
  const toast = page.getByTestId("archive-agent-failure-toast");
  await expect(toast).toBeVisible();
  await expect(toast).toContainText("Couldn't archive agent");
  await expect(toast).toContainText("host couldn't save the archive");
  await expect(toast).toContainText("BySpace home is writable");
  await expect(toast.getByRole("button", { name: "Retry" })).toBeVisible();
  const home = requireTestHome();
  await expect(toast).not.toContainText(home);
  await expect(toast).not.toContainText("save archived agent");
  await expect(toast).not.toContainText("blocked");
  return toast;
}

test.describe("Single agent archive failure visibility", () => {
  test("keeps a failed archive from History visible, restores the row, and retries after storage repair", async ({
    page,
  }) => {
    const session = await seedMockAgentWorkspace({
      repoPrefix: "archive-failure-history-",
      title: "History archive failure",
    });
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    try {
      await session.connection.waitForAgentUpsert(
        session.agentId,
        (snapshot) => snapshot.status === "idle",
        30_000,
      );
      await resetSeededPageState(page);
      await openSessions(page);
      await expectSessionRowNotArchived(page, "History archive failure");

      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: session.cwd,
        agentId: session.agentId,
      });

      const row = page.getByTestId(`agent-row-${getServerId()}-${session.agentId}`);
      await expect(row).toBeVisible({ timeout: 30_000 });
      const box = await row.boundingBox();
      if (!box) {
        throw new Error("Could not read the History row bounds for the long press.");
      }
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      await page.mouse.down();
      let toast;
      try {
        toast = await expectArchiveFailureToast(page);
      } finally {
        await page.mouse.up();
      }

      await expect(row).toBeVisible({ timeout: 30_000 });
      await expectSessionRowNotArchived(page, "History archive failure");
      await expect.poll(() => fetchArchivedAt(session.connection, session.agentId)).toBeNull();
      await expect(toast).toBeVisible();

      await brokenWrite.repair();
      const retryStartedAt = Date.now();
      await toast.getByRole("button", { name: "Retry" }).click();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      await expectArchivedAtOrAfter(session.connection, session.agentId, retryStartedAt);
      await expectSessionRowArchived(page, "History archive failure");
    } finally {
      await brokenWrite?.repair();
      await session.cleanup();
    }
  });

  test("keeps a failed slash quit archive visible after its tab closes and retries after repair", async ({
    page,
  }) => {
    const session = await seedMockAgentWorkspace({
      repoPrefix: "archive-failure-slash-",
      title: "Slash archive failure",
    });
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    try {
      await session.connection.waitForAgentUpsert(
        session.agentId,
        (snapshot) => snapshot.status === "idle",
        30_000,
      );
      await openAgentRoute(page, session);
      await expectWorkspaceTabVisible(page, session.agentId);
      const input = composerLocator(page);
      await expect(input).toBeEditable({ timeout: 30_000 });

      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: session.cwd,
        agentId: session.agentId,
      });
      await input.fill("/exit");
      await input.press("Enter");
      await expectWorkspaceTabHidden(page, session.agentId);
      const toast = await expectArchiveFailureToast(page);

      await expect.poll(() => fetchArchivedAt(session.connection, session.agentId)).toBeNull();
      await openSessions(page);
      await expectSessionRowNotArchived(page, "Slash archive failure");
      await expect(toast).toBeVisible();

      await brokenWrite.repair();
      const retryStartedAt = Date.now();
      await toast.getByRole("button", { name: "Retry" }).click();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      await expectArchivedAtOrAfter(session.connection, session.agentId, retryStartedAt);
      await expectSessionRowArchived(page, "Slash archive failure");
    } finally {
      await brokenWrite?.repair();
      await session.cleanup();
    }
  });

  test("keeps a failed workspace tab close visible across navigation and retries after repair", async ({
    page,
  }) => {
    const session = await seedMockAgentWorkspace({
      repoPrefix: "archive-failure-tab-",
      title: "Tab archive failure",
    });
    let brokenWrite: BrokenAgentRecordWrite | null = null;
    try {
      await session.connection.waitForAgentUpsert(
        session.agentId,
        (snapshot) => snapshot.status === "idle",
        30_000,
      );
      await openAgentRoute(page, session);
      await expectWorkspaceTabVisible(page, session.agentId);

      brokenWrite = await breakAgentRecordWrite({
        home: requireTestHome(),
        cwd: session.cwd,
        agentId: session.agentId,
      });
      await closeWorkspaceAgentTab(page, session.agentId);
      await expectWorkspaceTabHidden(page, session.agentId);
      const toast = await expectArchiveFailureToast(page);

      await expect.poll(() => fetchArchivedAt(session.connection, session.agentId)).toBeNull();
      await openSessions(page);
      await expectSessionRowNotArchived(page, "Tab archive failure");
      await expect(toast).toBeVisible();

      await brokenWrite.repair();
      const retryStartedAt = Date.now();
      await toast.getByRole("button", { name: "Retry" }).click();
      await expect(toast).toHaveCount(0, { timeout: 30_000 });
      await expectArchivedAtOrAfter(session.connection, session.agentId, retryStartedAt);
      await expectSessionRowArchived(page, "Tab archive failure");
    } finally {
      await brokenWrite?.repair();
      await session.cleanup();
    }
  });
});
