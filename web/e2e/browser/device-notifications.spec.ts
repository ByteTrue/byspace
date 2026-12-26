import { expect, test } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { openSettingsSection } from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";

test("a second tab cannot keep renewing a stale preview policy", async ({ page, context }) => {
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsSection(page, "notifications");
  const other = await context.newPage();
  try {
    await other.goto(page.url());
    const previews = other.getByRole("switch", { name: "Hide previews" });
    await expect(previews).not.toBeChecked();
    await page.getByRole("switch", { name: "Hide previews" }).click();
    await expect(previews).toBeChecked();
  } finally {
    await other.close();
  }
});

test("saved preferences redact real agent completion and a click opens the conversation", async ({
  page,
}) => {
  const agent = await seedMockAgentWorkspace({ repoPrefix: "notify-", title: "Private build" });
  try {
    // Keep the OS boundary inside the browser. The turn and attention plan run on the isolated daemon.
    await page.addInitScript(() => {
      class TestNotification extends EventTarget {
        static permission = "granted";
        constructor(title: string, options: NotificationOptions) {
          super();
          const button = document.createElement("button");
          button.dataset.testid = "os-notification";
          button.textContent = `${title}: ${options.body}`;
          button.style.cssText = "position:fixed;inset:0 auto auto 0;z-index:9999";
          button.addEventListener("click", () => this.dispatchEvent(new Event("click")));
          document.body.appendChild(button);
        }
        close() {
          document.querySelector('[data-testid="os-notification"]')?.remove();
        }
      }
      Object.defineProperty(window, "Notification", { value: TestNotification });
      Reflect.deleteProperty(window, "PushManager");
      Reflect.deleteProperty(Navigator.prototype, "serviceWorker");
    });
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsSection(page, "notifications");
    const toggle = (name: string) => page.getByRole("switch", { name, exact: true });
    for (const label of [
      "System notifications",
      "Agent permission",
      "Agent error",
      "Terminal needs input",
    ])
      await expect(toggle(label)).toBeChecked();
    await expect(toggle("Terminal finished")).not.toBeChecked();
    for (const label of ["Hide previews", "Agent finished"]) {
      await expect(toggle(label)).not.toBeChecked();
      await toggle(label).click();
      await expect(toggle(label)).toBeChecked();
      await expect(toggle(label)).toBeEnabled();
    }
    await page.reload();
    await expect(toggle("Hide previews")).toBeChecked();
    await expect(toggle("Agent finished")).toBeChecked();
    await agent.connection.agent.sendAgentMessage(agent.agentId, "Run a private build");
    const notice = page.getByTestId("os-notification");
    await expect(notice).toHaveText("BySpace: Open BySpace to view the update.", {
      timeout: 30000,
    });
    await notice.click();
    await expect
      .poll(() => new URL(page.url()).pathname)
      .toBe(buildHostWorkspaceRoute(getServerId(), agent.workspaceId));
    await expect(page.getByTestId("agent-chat-scroll")).toBeVisible();
  } finally {
    await agent.cleanup();
  }
});
