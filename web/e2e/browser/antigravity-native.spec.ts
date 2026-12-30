import { seedMixedSidebar } from "../support/helpers/sidebar";
import { appendFile, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test, type Page } from "../support/fixtures";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { openAgentRoute } from "../support/helpers/mock-agent";
import { chooseQuestionOption, submitQuestionAnswers } from "../support/helpers/questions";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { openSubagentsTrack } from "../support/helpers/subagents";

// No installed provider may be discovered, including before this spec configures its peer.
test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: Object.fromEntries(
        ["claude", "codex", "opencode", "pi"].map((id) => [id, { enabled: false }]),
      ),
    },
  },
});

async function nativeAgent(page: Page) {
  const directory = await mkdtemp(path.join(tmpdir(), "byspace-native-browser-"));
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "native-browser",
  });
  const workspace = await seedWorkspace({ repoPrefix: "native-browser-" });
  try {
    await connection.patchDaemonConfig({
      providers: {
        agy: {
          extends: "acp",
          label: "Antigravity",
          enabled: true,
          command: [
            process.execPath,
            path.resolve("e2e/fixtures/antigravity-native.mjs"),
            "acp",
            "--app-data-dir",
            directory,
          ],
        },
      },
    });
    const agent = await workspace.connection.agent.createAgent({
      provider: "agy",
      cwd: workspace.repoPath,
      workspaceId: workspace.workspaceId,
      title: "Native acceptance",
      model: "native-fixture",
      modeId: "full-access",
    });
    await openAgentRoute(page, { workspaceId: workspace.workspaceId, agentId: agent.id });
    await expect(
      page.getByRole("textbox", { name: "Message agent...", exact: true }),
    ).toBeEditable();
    return {
      directory,
      openParent: () =>
        openAgentRoute(page, { workspaceId: workspace.workspaceId, agentId: agent.id }),
      cleanup: async () => {
        await connection.agent.cancelAgent(agent.id);
        await workspace.cleanup();
        await connection.patchDaemonConfig({ removeProviders: ["agy"] });
        await connection.close();
        await rm(directory, { recursive: true, force: true });
      },
    };
  } catch (error) {
    await workspace.cleanup();
    await connection.patchDaemonConfig({ removeProviders: ["agy"] });
    await connection.close();
    await rm(directory, { recursive: true, force: true });
    throw error;
  }
}

async function prompt(page: Page, text: string): Promise<void> {
  const composer = page.getByRole("textbox", { name: "Message agent...", exact: true });
  await composer.fill(text);
  await composer.press("Enter");
}

test("native question remains answerable under auto-approval and records the chosen native value", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const native = await nativeAgent(page);
  try {
    await prompt(page, "Ask me a color");
    await expect(page.getByTestId("question-form-card")).toBeVisible();
    await expect(page.getByText("Native permission accepted.", { exact: true })).toBeVisible();
    const card = page.getByTestId("question-form-card");
    await expect(card.getByTestId("question-form-current-question")).toHaveText("Pick a color:");
    await expect(card.getByRole("radio")).toHaveCount(2);
    await expect(card.getByRole("radio", { name: "Red", exact: true })).toBeVisible();
    await expect(card.getByRole("radio", { name: "Blue", exact: true })).toBeVisible();
    await chooseQuestionOption(page, "Blue");
    await page.screenshot({ path: testInfo.outputPath("native-question-blue.png") });
    await submitQuestionAnswers(page);
    await expect(
      page.getByText('Native answer receipt: {"action":"accept","content":{"q1":"2"}}', {
        exact: true,
      }),
    ).toBeVisible();
    await expect(
      page.getByTestId("tool-call-badge").filter({ hasText: "Ask question" }),
    ).toHaveCount(1);
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    const receipts = await readFile(path.join(native.directory, "receipts.jsonl"), "utf8");
    await writeFile(testInfo.outputPath("native-receipts.jsonl"), receipts);
    expect(
      receipts
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line)),
    ).toEqual([
      { kind: "approval", result: { outcome: { outcome: "selected", optionId: "allow_once" } } },
      { kind: "question", result: { action: "accept", content: { q1: "2" } } },
    ]);
    await page.screenshot({ path: testInfo.outputPath("native-question-timeline.png") });
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await native.cleanup();
  }
});

test("dismissing a native question sends cancellation and permits another turn", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const native = await nativeAgent(page);
  try {
    await prompt(page, "Ask me a color");
    await expect(page.getByTestId("question-form-card")).toBeVisible();
    await page.getByTestId("question-form-dismiss").click();
    await expect(page.getByTestId("question-form-card")).toHaveCount(0);
    await expect(
      page.getByText('Native answer receipt: {"action":"cancel"}', { exact: true }),
    ).toBeVisible();
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    await prompt(page, "Quote an executor failure");
    await expect(
      page.getByTestId("assistant-message").filter({ hasText: "The documentation quotes" }),
    ).toHaveText("The documentation quotes agent executor error: example; this turn succeeded.");
    const receipts = await readFile(path.join(native.directory, "receipts.jsonl"), "utf8");
    expect(
      receipts
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line)),
    ).toContainEqual({ kind: "question", result: { action: "cancel" } });
    await writeFile(testInfo.outputPath("native-receipts.jsonl"), receipts);
    await page.screenshot({ path: testInfo.outputPath("native-question-canceled.png") });
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await native.cleanup();
  }
});

test("stopping a native question suppresses late updates and leaves the next turn usable", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const native = await nativeAgent(page);
  try {
    await prompt(page, "Ask and stop");
    await expect(page.getByTestId("question-form-card")).toBeVisible();
    await page.getByRole("button", { name: "Stop agent", exact: true }).click();
    await expect(page.getByTestId("question-form-card")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    await prompt(page, "Quote an executor failure");
    await expect(
      page.getByTestId("assistant-message").filter({ hasText: "The documentation quotes" }),
    ).toHaveText("The documentation quotes agent executor error: example; this turn succeeded.");
    await expect(
      page.getByText("Late canceled residue must stay hidden.", { exact: true }),
    ).toHaveCount(0);
    await expect(page.getByTestId("question-form-card")).toHaveCount(0);
    const receipts = await readFile(path.join(native.directory, "receipts.jsonl"), "utf8");
    expect(
      receipts
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line)),
    ).toContainEqual({ kind: "cancel" });
    await writeFile(testInfo.outputPath("native-receipts.jsonl"), receipts);
    await page.reload();
    await expect(
      page.getByTestId("assistant-message").filter({ hasText: "The documentation quotes" }),
    ).toHaveText("The documentation quotes agent executor error: example; this turn succeeded.");
    await expect(page.getByText("Couldn't refresh agent history.", { exact: true })).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("native-stop-recovered.png") });
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await native.cleanup();
  }
});

test("native executor failure is visible and a quoted error in the next turn is not a failure", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  await seedMixedSidebar(page);
  const native = await nativeAgent(page);
  try {
    await prompt(page, "Fail the native executor");
    await expect(page.getByTestId("sidebar-status-group-failed")).toBeVisible();
    await expect(
      page.getByTestId("assistant-message").filter({ hasText: "synthetic executor failure" }),
    ).toContainText("[System Error] agent executor error: synthetic executor failure");
    await page.screenshot({ path: testInfo.outputPath("native-executor-failed.png") });
    await prompt(page, "Quote an executor failure");
    await expect(
      page.getByTestId("assistant-message").filter({ hasText: "The documentation quotes" }),
    ).toHaveText("The documentation quotes agent executor error: example; this turn succeeded.");
    await expect(page.getByTestId("sidebar-status-group-failed")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("native-executor-recovered.png") });
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await native.cleanup();
  }
});

test("Subagents track opens native child output and retains its completed timeline without relayed duplicates", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const native = await nativeAgent(page);
  const child = "01234567-89ab-cdef-0123-456789abcdef";
  try {
    await prompt(page, "Delegate to native worker");
    await expect(page.getByText("Native delegation accepted.", { exact: true })).toBeVisible();
    await expect(page.getByTestId("subagents-track-header")).toHaveAccessibleName("1 working");
    await expect(page.getByText("Relayed synthetic-inspection", { exact: true })).toHaveCount(0);
    await expect(page.getByText("Relayed duplicate output", { exact: true })).toHaveCount(0);
    await openSubagentsTrack(page);
    const row = page.getByTestId(`subagents-track-row-${child}`);
    await expect(row).toContainText("Inspect synthetic input");
    await expect(
      row.getByRole("progressbar", { name: "Agent running", exact: true }),
    ).toBeVisible();
    await row.click();
    const panel = page.getByTestId("provider-subagent-panel").filter({ visible: true });
    await expect(
      panel.getByText("Native child is inspecting synthetic input.", { exact: true }),
    ).toBeVisible();
    await expect(panel.getByTestId("turn-working-indicator")).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("native-child-running.png") });

    // Emulate the native writer, not daemon state: the ordinary transcript poller must publish
    // both these rows and the parent's native idle notification without another parent prompt.
    const childTranscript = path.join(
      native.directory,
      "brain",
      child,
      ".system_generated",
      "logs",
      "transcript.jsonl",
    );
    const completed = [
      { type: "GENERIC", status: "DONE", content: "synthetic-inspection output" },
      {
        type: "PLANNER_RESPONSE",
        status: "DONE",
        content: "Native child completed the inspection.",
      },
    ];
    await appendFile(
      childTranscript,
      completed.map((step) => JSON.stringify(step)).join("\n") + "\n",
    );
    const parentTranscript = path.join(
      native.directory,
      "brain",
      "browser-native-parent",
      ".system_generated",
      "logs",
      "transcript.jsonl",
    );
    await appendFile(
      parentTranscript,
      JSON.stringify({
        type: "SYSTEM_MESSAGE",
        content: `<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-04T12:00:03Z sender=system content=Subagent ${child} has gone idle.\n</SYSTEM_MESSAGE>`,
      }) + "\n",
    );
    await expect(
      panel.getByText("Native child completed the inspection.", { exact: true }),
    ).toBeVisible();
    await expect(panel.getByTestId("turn-working-indicator")).toHaveCount(0);
    await expect(panel.getByTestId("tool-call-badge")).toHaveCount(1);
    await panel.getByRole("button", { name: "Run command", exact: true }).click();
    await expect(page.getByText("synthetic-inspection output", { exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("native-child-tool-output.png") });
    await page.keyboard.press("Escape");
    await page.screenshot({ path: testInfo.outputPath("native-child-completed.png") });
    await native.openParent();
    await expect(page.getByTestId("subagents-track-header")).toHaveAccessibleName("1 subagent");
    await openSubagentsTrack(page);
    await expect(row.getByRole("progressbar", { name: "Agent running", exact: true })).toHaveCount(
      0,
    );
    await row.click();
    await expect(
      panel.getByText("Native child completed the inspection.", { exact: true }),
    ).toBeVisible();
    await page.reload();
    await expect(
      page
        .getByTestId("provider-subagent-panel")
        .filter({ visible: true })
        .getByText("Native child completed the inspection.", { exact: true }),
    ).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("native-child-reopened.png") });
  } catch (error) {
    await writeFile(
      testInfo.outputPath("failure-ui.txt"),
      await page.locator("body").ariaSnapshot(),
    );
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    throw error;
  } finally {
    await native.cleanup();
  }
});
