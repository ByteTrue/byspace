import { execFileSync } from "node:child_process";
import { writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test, type Page } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { fillComposerDraft } from "../support/helpers/composer";

test.use({ hasTouch: true, viewport: { width: 320, height: 740 } });

async function openChanges(page: Page) {
  await page.getByTestId("workspace-explorer-toggle").filter({ visible: true }).tap();
  await page.getByTestId("explorer-tab-changes").tap();
}

async function comment(page: Page, file: number, body: string) {
  const bounds = await page.getByTestId(`diff-file-${file}-body`).boundingBox();
  if (!bounds) throw new Error("Missing diff body");
  const size = await page
    .getByTestId("git-diff-canvas")
    .evaluate((el) => parseFloat(getComputedStyle(el).fontSize));
  await page.touchscreen.tap(bounds.x + 80, bounds.y + Math.round(size * 1.5) * 1.5);
  const input = page.getByTestId("inline-review-editor-input");
  await expect(input).toBeFocused();
  await input.fill(body);
  await page.getByTestId("inline-review-editor-save").tap();
  await expect(page.getByText(body, { exact: true })).toBeVisible();
}

test("compact review jumps past a long file and attaches both comments only to the chosen agent", async ({
  page,
}) => {
  const gate = await installDaemonWebSocketGate(page);
  const session = await seedMockAgentWorkspace({ repoPrefix: "compact-review-", title: "Writer" });
  try {
    const reviewer = await session.connection.agent.createAgent({
      provider: "mock",
      workspaceId: session.workspaceId,
      cwd: session.cwd,
      title: "Reviewer",
      model: "ten-second-stream",
      modeId: "load-test",
    });
    await writeFile(path.join(session.cwd, "a.ts"), "export const a = 1;\n".repeat(800));
    await writeFile(path.join(session.cwd, "b.md"), "# Review notes\n");
    await session.connection.workspaceGit.checkoutRefresh(session.cwd);
    await openAgentRoute(page, { workspaceId: session.workspaceId, agentId: reviewer.id });
    await openAgentRoute(page, session);
    await openChanges(page);
    const next = page.getByRole("button", { name: "Next changed file" });
    const prev = page.getByRole("button", { name: "Previous changed file" });
    await expect(prev).toBeDisabled();
    await comment(page, 0, "Check the export");
    const scroll = page.getByTestId("git-diff-scroll");
    await scroll.evaluate((el) => {
      el.scrollTop = 7000;
    });
    await next.tap();
    await expect(page.getByTestId("diff-file-1-body")).toBeInViewport();
    await expect(next).toBeDisabled();
    await prev.tap();
    await expect(page.getByText("Check the export", { exact: true })).toBeInViewport();
    await next.tap();
    await comment(page, 1, "Check the title");
    await page.getByRole("button", { name: "Attach 2 comments" }).tap();
    await page.getByRole("menuitem", { name: "Reviewer", exact: true }).tap();
    await expect(page.getByTestId("compact-explorer-sidebar")).not.toBeVisible();
    const pill = page.getByTestId("composer-review-attachment-pill").filter({ visible: true });
    await expect(pill).toBeVisible();
    const switchTo = async (title: string) => {
      await page.getByTestId("workspace-tab-switcher-trigger").tap();
      const row = page
        .getByRole("dialog", { name: "Workspace tabs" })
        .getByRole("button", { name: title, exact: true });
      await expect(row).toHaveAccessibleDescription("Done");
      await row.tap();
      await expect(page).toHaveTitle(title);
    };
    await switchTo("Writer");
    await expect(pill).toHaveCount(0);
    await switchTo("Reviewer");
    await expect(pill).toBeVisible();
    gate.holdNextConnectionRequest("agent.message.send.request");
    await fillComposerDraft(page, "Review both changes");
    await page.getByRole("button", { name: "Send message", exact: true }).tap();
    await gate.waitForHeldConnectionRequest();
    expect(gate.getConnectionRequests("agent.message.send.request")[0]).toMatchObject({
      agentId: reviewer.id,
      attachments: [
        {
          type: "review",
          comments: [
            { filePath: "a.ts", lineNumber: 1, side: "new", body: "Check the export" },
            { filePath: "b.md", lineNumber: 1, side: "new", body: "Check the title" },
          ],
        },
      ],
    });
    gate.releaseHeldConnectionRequest();
    await gate.waitForServerMessage("agent.message.send.response");
    await expect(pill).toHaveCount(0);
  } finally {
    gate.restore();
    await session.cleanup();
  }
});

test("compact review opens Markdown and a binary image from the current diff", async ({ page }) => {
  const session = await seedMockAgentWorkspace({
    repoPrefix: "compact-review-files-",
    title: "Reader",
  });
  try {
    await writeFile(path.join(session.cwd, "a.md"), "# Local preview\n");
    await writeFile(
      path.join(session.cwd, "b.png"),
      Buffer.from(
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Y9ZQmcAAAAASUVORK5CYII=",
        "base64",
      ),
    );
    execFileSync("git", ["add", "a.md", "b.png"], { cwd: session.cwd });
    await session.connection.workspaceGit.checkoutRefresh(session.cwd);
    await openAgentRoute(page, session);
    await openChanges(page);
    await page.getByRole("button", { name: "Open a.md" }).tap();
    const preview = page.getByTestId("compact-workspace-preview");
    await expect(preview.getByTestId("file-markdown-preview")).toContainText("Local preview");
    await preview.getByRole("button", { name: "Close", exact: true }).tap();
    await openChanges(page);
    await page.getByRole("button", { name: "Next changed file" }).tap();
    await page.getByRole("button", { name: "Open b.png" }).tap();
    await expect(preview.getByTestId("image-file-preview-canvas")).toBeInViewport();
  } finally {
    await session.cleanup();
  }
});
