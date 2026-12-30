import { openAgentRoute } from "../support/helpers/mock-agent";
import path from "node:path";
import { mkdirSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { sendDraftToQueue } from "../support/helpers/composer";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { expect, test, type Page } from "../support/fixtures";
import { gotoWorkspace, clickNewChat } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

const peers = path.resolve(`.dev/provider-switch-peers-${process.pid}`);
mkdirSync(peers, { recursive: true });
const command = (label: string) => [
  process.execPath,
  path.resolve("e2e/fixtures/provider-switch.mjs"),
  label,
  path.join(peers, `${label}.log`),
  path.join(peers, `${label}.json`),
  path.join(peers, `${label}.gate`),
];
test.use({
  actionTimeout: 15_000,
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        ...Object.fromEntries(
          ["claude", "codex", "opencode", "pi"].map((id) => [id, { enabled: false }]),
        ),
        "switch-source": { extends: "acp", label: "Switch Source", command: command("source") },
        "switch-target": { extends: "acp", label: "Switch Target", command: command("target") },
      },
    },
  },
});

async function choose(page: Page, provider: string, model: string) {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  await page.getByTestId(`model-provider-${provider}`).click();
  await page.getByTestId(`model-row-${provider}-${model}`).click();
}

async function send(page: Page, text: string) {
  const composer = page
    .getByRole("textbox", { name: "Message agent...", exact: true })
    .filter({ visible: true });
  await composer.fill(text);
  await composer.press("Enter");
}

function targetPrompts() {
  try {
    return readFileSync(path.join(peers, "target.log"), "utf8")
      .split("\n")
      .filter((line) => line.includes('"method":"session/prompt"')).length;
  } catch {
    return 0;
  }
}

test("same chat switch is staged, cancelable, editable and survives reload", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  const workspace = await seedWorkspace({ repoPrefix: "provider-switch-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await choose(page, "switch-source", "base");
    await submitDraftAgent(page, "remember original context");
    await expect(
      page.getByText("source: remember original context; model base; thinking low", {
        exact: true,
      }),
    ).toBeVisible();
    const before = await workspace.connection.agent.fetchAgents({ scope: "active" });
    const agent = before.entries.find((entry) => entry.agent.provider === "switch-source")?.agent;
    expect(agent).toBeTruthy();
    const count = targetPrompts();
    await choose(page, "switch-target", "base");
    await expect(page.getByTestId("provider-switch-draft")).toContainText("Next message switches");
    expect(targetPrompts()).toBe(count);
    await page.reload();
    await expect(page.getByTestId("provider-switch-draft")).toContainText("Next message switches");
    expect(targetPrompts()).toBe(count);
    await page.getByRole("button", { name: "Cancel switch", exact: true }).click();
    await expect(page.getByTestId("provider-switch-draft")).toHaveCount(0);
    await choose(page, "switch-target", "base");
    await choose(page, "switch-target", "alt");
    await page.getByTestId("agent-thinking-selector").filter({ visible: true }).click();
    await page
      .getByTestId("combobox-desktop-container")
      .getByRole("option", { name: "High", exact: true })
      .click();
    await page.screenshot({ path: testInfo.outputPath("staged-switch.png") });
    await send(page, "continue on target");
    await expect(
      page.getByText("target: continue on target; model alt; thinking high", { exact: true }),
    ).toBeVisible();
    await expect(
      page.getByText("Switched from switch-source to switch-target", { exact: true }).first(),
    ).toBeVisible();
    await expect(
      page.getByTestId("user-message").getByText("remember original context", { exact: true }),
    ).toBeVisible();
    await expect(page.getByTestId("provider-switch-draft")).toHaveCount(0);
    const after = await workspace.connection.agent.fetchAgents({ scope: "active" });
    expect(after.entries.find((entry) => entry.agent.id === agent?.id)?.agent.provider).toBe(
      "switch-target",
    );
    expect(targetPrompts()).toBe(count + 1);
    await page.reload();
    await expect(
      page.getByText("target: continue on target; model alt; thinking high", { exact: true }),
    ).toBeVisible();
    await expect(
      page.getByTestId("user-message").getByText("remember original context", { exact: true }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("reloaded-same-chat.png") });
  } finally {
    await workspace.cleanup();
  }
});

test("edits during switch startup apply before the next turn", async ({ page }) => {
  const workspace = await seedWorkspace({ repoPrefix: "provider-switch-edit-" });
  try {
    const gate = await installDaemonWebSocketGate(page);
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await choose(page, "switch-source", "base");
    await submitDraftAgent(page, "original before edits");
    await expect(
      page.getByText("source: original before edits; model base; thinking low", { exact: true }),
    ).toBeVisible();
    await choose(page, "switch-target", "base");
    gate.holdNextServerMessage("agent.message.send.response");
    await send(page, "start target before edit");
    await gate.waitForHeldServerMessage("agent.message.send.response");
    await choose(page, "switch-target", "alt");
    gate.releaseHeldServerMessage("agent.message.send.response");
    await expect(page.getByTestId("provider-switch-draft")).toHaveCount(0);
    await send(page, "after startup edit");
    await expect(
      page.getByText("target: after startup edit; model alt; thinking low", { exact: true }),
    ).toBeVisible();
  } finally {
    await workspace.cleanup();
  }
});

test("immediate switch reconciles a lost response on desktop and compact without a prompt", async ({
  page,
  browser,
  baseURL,
}) => {
  test.setTimeout(300_000);
  const workspace = await seedWorkspace({ repoPrefix: "provider-now-" });
  const gate = await installDaemonWebSocketGate(page);
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await choose(page, "switch-source", "base");
    await submitDraftAgent(page, "prior history");
    await expect(
      page.getByText("source: prior history; model base; thinking low", { exact: true }),
    ).toBeVisible();
    const agents = await workspace.connection.agent.fetchAgents({ scope: "active" });
    const agent = agents.entries.find((entry) => entry.agent.provider === "switch-source")?.agent;
    if (!agent) throw new Error("Missing source");
    const phone = await browser.newPage({
      baseURL,
      storageState: await page.context().storageState(),
      viewport: { width: 390, height: 844 },
      hasTouch: true,
    });
    try {
      await openAgentRoute(phone, { workspaceId: workspace.workspaceId, agentId: agent.id });
      await expect(
        phone.getByText("source: prior history; model base; thinking low", { exact: true }),
      ).toBeVisible();
      const count = targetPrompts();
      await choose(page, "switch-target", "alt");
      gate.holdNextServerMessage("agent.provider.switch.response");
      await page.getByRole("button", { name: "Switch now", exact: true }).press("Enter");
      await gate.waitForHeldServerMessage("agent.provider.switch.response");
      await page.reload();
      for (const device of [phone, page]) {
        await expect(device.getByTestId("provider-switch-marker")).toHaveCount(1, {
          timeout: 45000,
        });
        await expect(device.getByTestId("provider-switch-draft")).toHaveCount(0);
        await expect(
          device.getByTestId("combined-model-selector").filter({ visible: true }),
        ).toContainText(/Alternative|alt/i);
        await expect(
          device.getByText("source: prior history; model base; thinking low", { exact: true }),
        ).toBeVisible();
      }
      expect(targetPrompts()).toBe(count);
      await send(page, "/hold");
      await expect(phone.getByText("target waiting", { exact: true })).toBeVisible({
        timeout: 45000,
      });
      await phone.getByTestId("combined-model-selector").filter({ visible: true }).click();
      await phone.getByTestId("agent-controls-model").click();
      await phone.getByTestId("model-provider-switch-source").click();
      await phone.getByTestId("model-row-switch-source-base").click();
      await expect(
        phone.getByRole("button", { name: "Interrupt and switch", exact: true }),
      ).toBeInViewport();
      await phone.getByRole("button", { name: "Interrupt and switch", exact: true }).click();
      await expect(page.getByTestId("provider-switch-marker")).toHaveCount(2, { timeout: 45000 });
      expect(targetPrompts()).toBe(count + 1);
    } finally {
      await phone.close();
    }
  } finally {
    await workspace.cleanup();
  }
});

test("queued switch holds on startup failure and survives reload for explicit retry", async ({
  page,
}, testInfo) => {
  const workspace = await seedWorkspace({ repoPrefix: "provider-switch-queue-" });
  test.setTimeout(300_000);
  const gate = await installDaemonWebSocketGate(page);
  const fail = path.join(peers, "target.gate");
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await choose(page, "switch-source", "base");
    await submitDraftAgent(page, "/hold");
    await expect(page.getByText("source waiting", { exact: true })).toBeVisible();
    const composer = page
      .getByRole("textbox", { name: "Message agent...", exact: true })
      .filter({ visible: true });
    await composer.fill("queued before boundary");
    await sendDraftToQueue(page);
    await expect(page.getByText("queued before boundary", { exact: true })).toBeVisible();
    await choose(page, "switch-target", "alt");
    writeFileSync(fail, "fail");
    gate.holdNextServerMessage("agent.queue.admit.response");
    await composer.fill("queued target request");
    await sendDraftToQueue(page);
    await gate.waitForHeldServerMessage("agent.queue.admit.response");
    await composer.fill("queued follow-up");
    await sendDraftToQueue(page);
    await expect(
      page.getByRole("button", {
        name: /Send queued message now|Interrupt and send queued switch now/,
      }),
    ).toHaveCount(3);
    await expect(page.getByTestId("provider-switch-draft")).toHaveCount(0);
    const count = targetPrompts();
    await page.getByRole("button", { name: "Stop agent", exact: true }).click();
    const resume = page.getByRole("button", { name: "Resume queue", exact: true });
    await resume.click();
    await expect(
      page.getByText("source: queued before boundary; model base; thinking low", { exact: true }),
    ).toBeVisible();
    await expect(resume).toBeVisible();
    expect(targetPrompts()).toBe(count);
    await page.reload();
    await expect(resume).toBeVisible();
    await expect(page.getByText("queued follow-up", { exact: true })).toBeVisible();
    rmSync(fail);
    await resume.click();
    await expect(
      page.getByText("target: queued target request; model alt; thinking low", { exact: true }),
    ).toBeVisible();
    await expect(
      page.getByText("target: queued follow-up; model alt; thinking low", { exact: true }),
    ).toBeVisible();
    await expect(page.getByTestId("provider-switch-marker")).toHaveCount(1, { timeout: 45000 });
    expect(targetPrompts()).toBe(count + 2);
    await page.screenshot({ path: testInfo.outputPath("queued-switch-recovered.png") });
  } finally {
    rmSync(fail, { force: true });
    await workspace.cleanup();
  }
});
