import type { Page, WebSocketRoute } from "@playwright/test";
import { expect, test } from "../support/fixtures";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { expectComposerVisible } from "../support/helpers/composer";
import { expectAgentIdle } from "../support/helpers/agent-stream";
import {
  openAttachmentMenu,
  openGithubPickerFromMenu,
  attachImageFromMenu,
  expectAttachmentPill,
  removeAttachmentPill,
  openImageLightbox,
  closeImageLightbox,
  pressInterruptShortcut,
  expectComposerDraft,
  expectComposerDisabled,
  expectComposerEditable,
  expectAttachButtonDisabled,
  fillComposerDraft,
  dropFileOnComposer,
  sendDraftToQueue,
  expectQueuedMessageButton,
  startRunningMockAgent,
  selectGithubOption,
  expectGithubAttachmentPill,
  openGithubWorkspace,
} from "../support/helpers/composer";
import {
  delayBrowserAgentCreatedStatus,
  openNewWorkspaceComposer,
} from "../support/helpers/new-workspace";
import { gotoAppShell } from "../support/helpers/app";
import {
  waitForSidebarHydration,
  switchWorkspaceViaSidebar,
} from "../support/helpers/workspace-ui";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { canCreateGithubFixtures, createTempGithubRepo } from "../support/helpers/github-fixtures";
import { getServerId } from "../support/helpers/server-id";
import { openFileExplorer } from "../support/helpers/file-explorer";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import type { ForgeSearchItem, ForgeSearchRequest, ForgeSearchResponse } from "@/protocol/messages";

const MINIMAL_PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
  "base64",
);

const TEST_IMAGE = { name: "test.png", mimeType: "image/png", buffer: MINIMAL_PNG };
const TEST_JSON = {
  name: "config.json",
  mimeType: "application/json",
  buffer: Buffer.from(JSON.stringify({ composer: "drop" })),
};

async function interceptForgeSearch(page: Page) {
  const searches = new Map<string, { socket: WebSocketRoute; requestId: string }>();
  await page.routeWebSocket(daemonWsRoutePattern(), (socket) => {
    const daemon = socket.connectToServer();
    socket.onMessage((frame) => {
      if (typeof frame === "string") {
        const { message } = JSON.parse(frame) as { message?: ForgeSearchRequest };
        if (message?.type === "forge.search.request") {
          searches.set(message.query, { socket, requestId: message.requestId });
          return;
        }
      }
      daemon.send(frame);
    });
  });

  return async function waitForSearch(query: string) {
    await expect.poll(() => searches.has(query)).toBe(true);
    const search = searches.get(query);
    if (!search) throw new Error(`Missing forge search request for "${query}"`);

    return (items: ForgeSearchItem[]) => {
      const response: ForgeSearchResponse = {
        type: "forge.search.response",
        payload: { requestId: search.requestId, items, authState: "authenticated", error: null },
      };
      search.socket.send(JSON.stringify({ type: "session", message: response }));
    };
  };
}

test.describe("Composer attachments", () => {
  test("Plus menu shows image and GitHub options", async ({ page, withWorkspace }) => {
    test.setTimeout(60_000);
    const workspace = await withWorkspace({ prefix: "attach-plus-" });
    await workspace.navigateTo();
    await clickNewChat(page);
    await expectComposerVisible(page);

    await openAttachmentMenu(page);

    await expect(page.getByTestId("message-input-attachment-menu-item-image")).toBeVisible();
    await expect(page.getByTestId("message-input-attachment-menu-item-github")).toBeVisible();
  });

  test("GitHub combobox does not render until the picker is opened", async ({
    page,
    withWorkspace,
  }) => {
    test.setTimeout(60_000);
    const workspace = await withWorkspace({ prefix: "attach-gh-lazy-" });
    await workspace.navigateTo();
    await clickNewChat(page);
    await expectComposerVisible(page);

    await expect(page.getByTestId("combobox-desktop-container")).not.toBeVisible();

    await openGithubPickerFromMenu(page);

    await expect(page.getByPlaceholder("Search issues and PRs...")).toBeVisible({ timeout: 5_000 });
    await expect(
      page.getByTestId("combobox-empty-text").or(page.getByText("Searching...")),
    ).toBeVisible({ timeout: 10_000 });
  });

  test("forge picker waits for the latest search before allowing attachment", async ({
    page,
    withWorkspace,
  }) => {
    const workspace = await withWorkspace({ prefix: "attach-forge-pending-" });
    const issue: ForgeSearchItem = {
      kind: "issue",
      number: 7,
      title: "Previous issue",
      url: "https://github.com/byspace-e2e/synthetic/issues/7",
      state: "open",
      body: null,
      labels: [],
    };
    const changeRequest: ForgeSearchItem = {
      ...issue,
      kind: "change_request",
      title: "Latest change request",
      url: "https://github.com/byspace-e2e/synthetic/pull/7",
    };
    const waitForSearch = await interceptForgeSearch(page);

    await gotoWorkspace(page, workspace.workspaceId);
    const draft = "Keep this draft while searching";
    await fillComposerDraft(page, draft);
    await openAttachmentMenu(page);
    await page.getByTestId("message-input-attachment-menu-item-github").click();
    const search = page.getByPlaceholder("Search issues and PRs...");
    const previousOption = page.getByTestId("composer-github-option-issue:7");
    const latestOption = page.getByTestId("composer-github-option-change_request:7");
    const attachments = page.getByTestId("composer-github-attachment-pill");
    const initialReply = await waitForSearch("");
    initialReply([issue]);
    await expect(previousOption).toBeVisible();

    await search.fill("previous");
    const olderReply = await waitForSearch("previous");
    await search.fill("latest");
    const latestReply = await waitForSearch("latest");
    await search.press("Enter");
    await expect(search).toBeVisible();
    await expect(attachments).toHaveCount(0);
    await expect(page.getByRole("option")).toHaveCount(0);

    olderReply([issue]);
    // Keep the newer query pending after the older reply reaches the app.
    await search.press("Enter");
    await expect(search).toBeVisible();
    await expect(attachments).toHaveCount(0);
    await expect(page.getByRole("option")).toHaveCount(0);

    latestReply([changeRequest]);
    await expect(latestOption).toBeVisible();
    await expect(previousOption).toHaveCount(0);
    await search.press("ArrowDown");
    await search.press("Enter");
    await expect(search).toBeHidden();
    await expect(attachments).toHaveCount(1);
    await expect(attachments).toContainText("Latest change request");
    await expectComposerDraft(page, draft);
  });

  test("GitHub issue attachment pill visible after search and selection", async ({ page }) => {
    test.setTimeout(120_000);
    if (!canCreateGithubFixtures()) {
      test.skip(true, "Requires gh auth with the delete_repo scope");
    }

    const ghRepo = await createTempGithubRepo({
      category: "attach-issue",
      issues: [{ title: "fix: attach-issue-unique-alpha" }],
      prs: [{ title: "feat: attach-issue-dummy-pr", state: "open" }],
      // The picker searches by title; GitHub indexes a new issue seconds later.
      waitForSearchIndex: true,
    });
    let handle: Awaited<ReturnType<typeof openGithubWorkspace>> | null = null;
    try {
      handle = await openGithubWorkspace(page, ghRepo.prs[0].localPath);
      await clickNewChat(page);
      await expectComposerVisible(page);

      await selectGithubOption(
        page,
        "attach-issue-unique-alpha",
        `issue:${ghRepo.issues[0].number}`,
      );

      await expectGithubAttachmentPill(page, {
        number: ghRepo.issues[0].number,
        title: ghRepo.issues[0].title,
      });
    } finally {
      await handle?.cleanup();
      await ghRepo.cleanup();
    }
  });

  test("GitHub PR attachment pill visible after search and selection", async ({ page }) => {
    test.setTimeout(120_000);
    if (!canCreateGithubFixtures()) {
      test.skip(true, "Requires gh auth with the delete_repo scope");
    }

    const ghRepo = await createTempGithubRepo({
      category: "attach-pr",
      prs: [{ title: "feat: attach-pr-unique-beta", state: "open" }],
      waitForSearchIndex: true,
    });
    let handle: Awaited<ReturnType<typeof openGithubWorkspace>> | null = null;
    try {
      handle = await openGithubWorkspace(page, ghRepo.prs[0].localPath);
      await clickNewChat(page);
      await expectComposerVisible(page);

      // The option id is built from the forge search kind, which is
      // "change_request" for a PR (not "pr").
      await selectGithubOption(
        page,
        "attach-pr-unique-beta",
        `change_request:${ghRepo.prs[0].number}`,
      );

      await expectGithubAttachmentPill(page, {
        number: ghRepo.prs[0].number,
        title: ghRepo.prs[0].title,
      });
    } finally {
      await handle?.cleanup();
      await ghRepo.cleanup();
    }
  });

  test.fixme("workspace-review pill suppresses on X-click and reappears after send", async () => {
    // The review attachment is created via InlineReviewEditor in surface.tsx (addComment action).
    // Automating this requires: a workspace with staged changes, navigating to the diff panel,
    // hovering the gutter "+" button, typing a comment, and submitting. A dedicated
    // helpers/review.ts with addInlineReviewComment(page, filePath, lineNumber, comment) is
    // needed before this can be exercised end-to-end.
  });

  test("image lightbox opens on pill click and closes on Escape", async ({
    page,
    withWorkspace,
  }) => {
    test.setTimeout(60_000);
    const workspace = await withWorkspace({ prefix: "attach-lightbox-" });
    await workspace.navigateTo();
    await clickNewChat(page);
    await expectComposerVisible(page);

    await attachImageFromMenu(page, TEST_IMAGE);
    await expectAttachmentPill(page, "composer-image-attachment-pill");

    await openImageLightbox(page);
    await closeImageLightbox(page);
  });

  test("image attachment pill renders after file is selected", async ({ page, withWorkspace }) => {
    test.setTimeout(60_000);
    const workspace = await withWorkspace({ prefix: "attach-pill-" });
    await workspace.navigateTo();
    await clickNewChat(page);
    await expectComposerVisible(page);

    await attachImageFromMenu(page, TEST_IMAGE);

    await expectAttachmentPill(page, "composer-image-attachment-pill");
  });

  test("dropped JSON file renders as a file attachment in active chat", async ({
    page,
    withWorkspace,
  }) => {
    test.setTimeout(60_000);
    const workspace = await withWorkspace({ prefix: "attach-drop-json-" });
    await workspace.navigateTo();
    await clickNewChat(page);
    await expectComposerVisible(page);

    await dropFileOnComposer(page, TEST_JSON);

    await expectAttachmentPill(page, "composer-file-attachment-pill");
  });

  test("dropped JSON file renders as a file attachment in New Workspace", async ({ page }) => {
    test.setTimeout(120_000);
    const workspace = await seedWorkspace({ repoPrefix: "attach-drop-new-workspace-" });

    try {
      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await switchWorkspaceViaSidebar({
        page,
        serverId: getServerId(),
        workspaceId: workspace.workspaceId,
      });

      await openNewWorkspaceComposer(page, {
        projectKey: workspace.projectKey,
        projectDisplayName: workspace.projectDisplayName,
      });

      await dropFileOnComposer(page, TEST_JSON);

      await expectAttachmentPill(page, "composer-file-attachment-pill");
    } finally {
      await workspace.cleanup();
    }
  });

  test("clicking the X on an image pill removes it", async ({ page, withWorkspace }) => {
    test.setTimeout(60_000);
    const workspace = await withWorkspace({ prefix: "attach-remove-" });
    await workspace.navigateTo();
    await clickNewChat(page);
    await expectComposerVisible(page);

    await attachImageFromMenu(page, TEST_IMAGE);
    await expectAttachmentPill(page, "composer-image-attachment-pill");

    await removeAttachmentPill(page, "composer-image-attachment-pill", "Remove image attachment");

    await expect(page.getByTestId("composer-image-attachment-pill")).toHaveCount(0, {
      timeout: 5_000,
    });
  });

  test("submitting while agent is running queues the message and clears the draft", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    const agent = await startRunningMockAgent(page, {
      prefix: "attach-queue-",
      model: "one-minute-stream",
      prompt: "Stay running for queue test.",
    });
    try {
      await fillComposerDraft(page, "queued draft text");
      await sendDraftToQueue(page);

      await expectQueuedMessageButton(page);
      await expectComposerDraft(page, "");
    } finally {
      await agent.cleanup();
    }
  });

  test("Escape interrupt cancels the running agent and preserves composer draft", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    const agent = await startRunningMockAgent(page, {
      prefix: "attach-interrupt-",
      model: "ten-second-stream",
      prompt: "Stay running for interrupt test.",
    });
    try {
      await fillComposerDraft(page, "preserve me");
      await pressInterruptShortcut(page);

      await expectAgentIdle(page, 15_000);
      await expectComposerDraft(page, "preserve me");
    } finally {
      await agent.cleanup();
    }
  });

  test("Escape cancels file creation without interrupting the running agent", async ({ page }) => {
    test.setTimeout(120_000);
    const agent = await startRunningMockAgent(page, {
      prefix: "file-create-escape-",
      model: "one-minute-stream",
      prompt: "Stay running while a file draft is cancelled.",
    });
    try {
      await openFileExplorer(page);
      await page.getByTestId("files-new-file").click();
      const nameInput = page.getByTestId("file-explorer-name-input");
      await expect(nameInput).toBeVisible();

      await nameInput.press("Escape");

      await expect(nameInput).toBeHidden();
      await expect(page.getByRole("button", { name: /stop|cancel/i }).first()).toBeVisible();
    } finally {
      await agent.cleanup();
    }
  });

  test("composer is locked while new workspace agent is being created", async ({ page }) => {
    test.setTimeout(120_000);
    const serverId = getServerId();

    const agentCreatedDelay = await delayBrowserAgentCreatedStatus(page);
    const workspace = await seedWorkspace({ repoPrefix: "attach-lock-" });

    try {
      await gotoAppShell(page);
      await waitForSidebarHydration(page);
      await switchWorkspaceViaSidebar({
        page,
        serverId,
        workspaceId: workspace.workspaceId,
      });

      await openNewWorkspaceComposer(page, {
        projectKey: workspace.projectKey,
        projectDisplayName: workspace.projectDisplayName,
      });
      await fillComposerDraft(page, "lock test prompt");
      const createButton = page
        .getByTestId("message-input-root")
        .getByRole("button", { name: "Create" });
      await expect(createButton).toBeVisible({ timeout: 30_000 });
      await createButton.click();

      await agentCreatedDelay.waitForCreateRequest();
      await agentCreatedDelay.waitForDelayedCreatedStatus();

      await expectComposerDisabled(page);
      await expectAttachButtonDisabled(page);

      agentCreatedDelay.release();

      await expectComposerEditable(page);
    } finally {
      agentCreatedDelay.release();
      await workspace.cleanup();
    }
  });
});
