import { test, expect } from "../support/fixtures";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import {
  attachImageFromMenu,
  composerLocator,
  expectAttachmentPill,
  expectComposerDraft,
  expectComposerVisible,
  fillComposerDraft,
  sendDraftToQueue,
  submitMessage,
} from "../support/helpers/composer";
import { expectRunningAgentChrome } from "../support/helpers/agent-stream";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";

const image = {
  name: "private.png",
  mimeType: "image/png",
  buffer: Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
    "base64",
  ),
};

test("two devices share only admitted rows and reconcile a lost reply across Agents", async ({
  page,
  browser,
  baseURL,
}) => {
  test.setTimeout(300_000);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "shared-queue-",
    title: "Shared queue",
    model: "one-minute-stream",
  });
  const sibling = await seedMockAgentWorkspace({
    repoPrefix: "other-queue-",
    title: "Other queue",
    model: "one-minute-stream",
  });
  const gate = await installDaemonWebSocketGate(page);
  try {
    await page.setViewportSize({ width: 1440, height: 900 });
    await openAgentRoute(page, agent);
    await expectComposerVisible(page);
    const phone = await browser.newPage({
      baseURL,
      storageState: await page.context().storageState(),
      viewport: { width: 390, height: 844 },
      hasTouch: true,
    });
    try {
      await openAgentRoute(phone, agent);
      await expectComposerVisible(phone);
      await submitMessage(page, "Withhold synthetic user message until interrupted.");
      await expectRunningAgentChrome(page, "Shared queue");
      gate.holdNextServerMessage("agent.queue.admit.response");
      await fillComposerDraft(page, "First shared row");
      await sendDraftToQueue(page);
      await expect(page.getByText("First shared row", { exact: true })).toBeVisible();
      await expect(phone.getByText("First shared row", { exact: true })).toBeVisible();
      await expect(phone.getByText("Owner", { exact: true })).toBeVisible();
      await gate.waitForHeldServerMessage("agent.queue.admit.response");
      await fillComposerDraft(page, "Second shared row");
      await sendDraftToQueue(page);
      await expect(phone.getByText("Second shared row", { exact: true })).toBeVisible();
      await fillComposerDraft(page, "Private follow-up");
      await attachImageFromMenu(page, image);
      await expectAttachmentPill(page, "composer-image-attachment-pill");
      await page.reload();
      await expectComposerDraft(page, "Private follow-up");
      await expectAttachmentPill(page, "composer-image-attachment-pill");
      await gate.waitForServerMessage("agent.message.get_delivery.response");
      await openAgentRoute(page, sibling);
      await expectComposerDraft(page, "");
      await submitMessage(page, "Withhold synthetic user message until interrupted.");
      await expectRunningAgentChrome(page, "Other queue");
      await fillComposerDraft(page, "Other Agent only");
      await sendDraftToQueue(page);
      await expect(page.getByText("Other Agent only", { exact: true })).toBeVisible();
      await openAgentRoute(page, agent);
      await expectComposerDraft(page, "Private follow-up");
      await expectAttachmentPill(page, "composer-image-attachment-pill");
      await expect(page.getByText("First shared row", { exact: true })).toHaveCount(1);
      await expect(page.getByText("Other Agent only", { exact: true })).toHaveCount(0);
      await expectComposerDraft(phone, "");
      await expect(phone.getByTestId("composer-image-attachment-pill")).toHaveCount(0);
      expect(gate.getConnectionRequests("agent.queue.admit.request")).toHaveLength(3);
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(2);

      // Both devices try to edit the same message. Deliver the losing edit last.
      gate.holdNextConnectionRequest("agent.queue.withdraw.request");
      await page.getByRole("button", { name: "Edit queued message" }).first().click();
      await gate.waitForHeldConnectionRequest();
      const edit = phone.getByRole("button", { name: "Edit queued message" }).first();
      await edit.focus();
      await phone.keyboard.press("Tab");
      await expect(
        phone.getByRole("button", { name: "Send queued message now" }).first(),
      ).toBeFocused();
      await phone.keyboard.press("Shift+Tab");
      await phone.keyboard.press("Enter");
      await expectComposerDraft(phone, "First shared row");
      await expect(composerLocator(phone)).toBeFocused();
      gate.releaseHeldConnectionRequest();
      await expect(page.getByText(/Could not confirm this change/)).toBeVisible();
      await expectComposerDraft(page, "Private follow-up");
      await expectAttachmentPill(page, "composer-image-attachment-pill");
      await expect(page.getByText("First shared row", { exact: true })).toHaveCount(0);
      await expect(page.getByText("Second shared row", { exact: true })).toBeVisible();

      await fillComposerDraft(phone, "Replacement");
      await sendDraftToQueue(phone);
      await expect(page.getByText("Replacement", { exact: true })).toBeVisible();
      for (let n = 1; n <= 8; n++) {
        await fillComposerDraft(phone, `Queued sibling ${n}`);
        await sendDraftToQueue(phone);
      }
      const remove = phone.getByRole("button", { name: "Remove queued message" });
      await expect(remove).toHaveCount(10, { timeout: 20000 });
      await phone.setViewportSize({ width: 360, height: 480 });
      await fillComposerDraft(phone, "Keep\nthis\nmultiline\ndraft");
      await remove.last().focus();
      await expect(remove.last()).toBeInViewport();
      await expect(composerLocator(phone)).toBeInViewport();
      await phone.keyboard.press("Enter");
      await expect(remove).toHaveCount(9);
      await expectComposerDraft(phone, "Keep\nthis\nmultiline\ndraft");
      await page.getByRole("button", { name: "Send queued message now" }).nth(1).click();
      await expect(page.getByTestId("user-message").filter({ hasText: "Replacement" })).toHaveCount(
        1,
      );
      await expect(
        phone.getByTestId("user-message").filter({ hasText: "Replacement" }),
      ).toHaveCount(1);
      await expect(remove).toHaveCount(8);
      await expect(
        page.getByTestId("user-message").filter({ hasText: "First shared row" }),
      ).toHaveCount(0);
      expect(gate.getConnectionRequests("agent.queue.promote.request")).toHaveLength(1);
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(2);
      await openAgentRoute(page, sibling);
      await expect(page.getByText("Other Agent only", { exact: true })).toBeVisible();
    } finally {
      await phone.close();
    }
  } finally {
    gate.restore();
    await agent.connection.agent.cancelAgent(agent.agentId);
    await sibling.connection.agent.cancelAgent(sibling.agentId);
    await agent.cleanup();
    await sibling.cleanup();
  }
});
