import { expect, test } from "../support/fixtures";
import {
  attachImageFromMenu,
  composerLocator,
  expectComposerDraft,
} from "../support/helpers/composer";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { openSubagentsTrack, seedParentWithSubagent } from "../support/helpers/subagents";

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

test("expanded composer preserves the live selection, draft and image through Back and resize", async ({
  page,
}) => {
  await page.addInitScript(() => {
    class Watcher extends EventTarget {
      constructor() {
        super();
        window.addEventListener("system-back", this.close);
      }
      close = () => {
        this.destroy();
        this.dispatchEvent(new Event("close"));
      };
      destroy() {
        window.removeEventListener("system-back", this.close);
      }
    }
    Object.defineProperty(window, "CloseWatcher", { value: Watcher });
  });
  const session = await seedMockAgentWorkspace({ repoPrefix: "compact-compose-", title: "Draft" });
  try {
    await openAgentRoute(page, session);
    const input = composerLocator(page);
    await attachImageFromMenu(page, {
      name: "test.png",
      mimeType: "image/png",
      buffer: Buffer.from(
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
        "base64",
      ),
    });
    const image = page.getByTestId("composer-image-attachment-pill");
    await expect(image).toBeVisible();
    await input.fill("before after");
    await input.evaluate((field: HTMLTextAreaElement) => field.setSelectionRange(7, 7));
    const expand = page.getByRole("button", { name: "Expand message" });
    await expand.click();
    const editor = page.getByTestId("compact-message-editor");
    await expect(editor).toBeVisible();
    await expect(editor.getByTestId("composer-image-attachment-pill")).toBeVisible();
    await page.keyboard.insertText("中间 ");
    await page.setViewportSize({ width: 390, height: 390 });
    await expect(editor).toBeInViewport({ ratio: 1 });
    await expect(editor.getByRole("textbox")).toHaveValue("before 中间 after");
    const url = page.url();
    await page.evaluate(() => window.dispatchEvent(new Event("system-back")));
    await expect(page).toHaveURL(url);
    await expect(editor).toBeHidden();
    await expectComposerDraft(page, "before 中间 after");
    await expect(image).toBeVisible();
    await expand.click();
    await editor.getByRole("textbox").fill("second\nline");
    await page.setViewportSize({ width: 1100, height: 844 });
    await expect(editor).toBeHidden();
    await expect(expand).toHaveCount(0);
    await expectComposerDraft(page, "second\nline");
    await expect(image).toBeVisible();
  } finally {
    await session.cleanup();
  }
});

test("inset swipes navigate workspace panels, leaving system edges and text scroll alone", async ({
  page,
}) => {
  const session = await seedMockAgentWorkspace({ repoPrefix: "compact-swipe-", title: "Swipe" });
  try {
    await openAgentRoute(page, session);
    const cdp = await page.context().newCDPSession(page);
    async function swipe(x: number, y: number, dx: number, dy = 0) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
      for (let i = 1; i <= 5; i++)
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchMove",
          touchPoints: [{ x: x + (dx * i) / 5, y: y + (dy * i) / 5 }],
        });
      await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    }
    const sidebar = page.locator('[data-sidebar="sidebar"][data-mobile="true"]');
    const explorer = page.getByTestId("compact-explorer-sidebar");
    const input = composerLocator(page);
    await input.fill("scroll\n".repeat(60));
    await expect.poll(async () => (await input.boundingBox())?.height).toBeGreaterThan(100);
    const box = await input.boundingBox();
    await input.evaluate((field) => {
      field.scrollTop = 0;
    });
    await swipe(38, box!.y + 85, 0, -60);
    await expect.poll(() => input.evaluate((field) => field.scrollTop)).toBeGreaterThan(0);
    await swipe(38, box!.y + 20, 145);
    await swipe(4, 240, 145);
    await swipe(190, 240, 145);
    await swipe(38, 240, 80, 170);
    await expect(sidebar).toBeHidden();
    await swipe(38, 240, 145);
    await expect(sidebar).toBeInViewport({ ratio: 1 });
    await swipe(352, 240, -145);
    await expect(sidebar).toBeHidden();
    await swipe(352, 240, -145);
    await expect(explorer).toBeInViewport({ ratio: 1 });
    await swipe(38, 240, 145);
    await expect(explorer).toBeHidden();
    await expect(input).toHaveValue("scroll\n".repeat(60));
  } finally {
    await session.cleanup();
  }
});

test("a managed child opens over the parent's draft without adding a workspace tab", async ({
  page,
}) => {
  const workspace = await seedWorkspace({ repoPrefix: "compact-child-" });
  try {
    const agents = await seedParentWithSubagent(workspace, {
      parentTitle: "Parent conversation",
      childTitle: "Child conversation",
    });
    await openAgentRoute(page, { workspaceId: agents.workspaceId, agentId: agents.parent.id });
    await composerLocator(page).fill("parent draft");
    await openSubagentsTrack(page);
    await page.getByTestId(`subagents-track-row-${agents.child.id}`).click();
    const child = page.getByTestId("compact-workspace-preview");
    await expect(child).toContainText("Child conversation");
    await expect(child.getByRole("textbox", { name: "Message agent..." })).toBeVisible();
    await child.getByRole("button", { name: "Close", exact: true }).click();
    await expectComposerDraft(page, "parent draft");
    await page.getByTestId("workspace-tab-switcher-trigger").click();
    const tabs = page.getByRole("dialog", { name: "Workspace tabs" });
    await expect(tabs).toContainText("Parent conversation");
    await expect(tabs).not.toContainText("Child conversation");
  } finally {
    await workspace.cleanup();
  }
});
