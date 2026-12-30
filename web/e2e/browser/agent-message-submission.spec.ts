import type { Locator, Page } from "@playwright/test";
import { expect, test as baseTest } from "../support/fixtures";
import {
  awaitToolCall,
  expectAgentIdle,
  expectAgentReadyToInterrupt,
  expectAgentSurfacesIdle,
  expectInlineWorkingIndicator,
  expectRunningAgentChrome,
  expectVisibleAgentSurfacesIdle,
} from "../support/helpers/agent-stream";
import { gateNextAgentMessage } from "../support/helpers/agent-message-gate";
import {
  attachImageFromMenu,
  expectComposerDraft,
  expectComposerEditable,
  expectAttachmentPill,
  expectComposerVisible,
  cancelAgent,
  composerLocator,
  fillComposerDraft,
  sendDraftToQueue,
  startRunningMockAgent,
  submitMessage,
} from "../support/helpers/composer";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  createAgentTabFromMenu,
  waitForWorkspaceTabsVisible,
} from "../support/helpers/workspace-tabs";
import { getServerId } from "../support/helpers/server-id";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { WORKSPACE_DECK_MAX_MOUNTED_WORKSPACES } from "@/screens/workspace/workspace-deck-retention";
import { delayBrowserAgentCreatedStatus } from "../support/helpers/new-workspace";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { gotoAppShell, openSettings, selectModel } from "../support/helpers/app";
import { openSettingsSection } from "../support/helpers/settings";
import { observeTimelineSubscriptions } from "../support/helpers/timeline-delivery";
import {
  expectResumeOverflowFallsBackToOneTail,
  rememberTimelineRequestCounts,
} from "../support/helpers/timeline-resume";
import {
  waitForWorkspaceInSidebar,
  workspaceDeckEntryLocator,
} from "../support/helpers/workspace-ui";
import { expectInFlightForkAvailable } from "../support/helpers/assistant-fork";
import {
  scrollTimelineToNewestLoadedEdge,
  scrollTimelineUntilOlderHistoryIsReachable,
} from "../support/helpers/timeline-pagination";
import {
  appendSettledTimelineTurns,
  createSettledMockAgent,
  createSmallAssistantPng,
  emitSettledAssistantImage,
  expectAssistantImageRendered,
} from "../support/helpers/assistant-images";

const IMAGE = {
  name: "message-submission.png",
  mimeType: "image/png",
  buffer: Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
    "base64",
  ),
};

async function pasteFollowUpImage(page: Page) {
  await composerLocator(page).evaluate((element, base64) => {
    const clipboardData = new DataTransfer();
    const bytes = Uint8Array.from(atob(base64), (char) => char.charCodeAt(0));
    clipboardData.items.add(new File([bytes], "follow-up.png", { type: "image/png" }));
    element.dispatchEvent(
      new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData }),
    );
  }, IMAGE.buffer.toString("base64"));
}

interface SubmissionScenario {
  existingPrompt: string;
}

interface DraftCreateScenario {
  workspaceId: string;
  agentCreatedDelay: Awaited<ReturnType<typeof delayBrowserAgentCreatedStatus>>;
}

interface RejectionScenario {
  errorMessage: string;
}

interface UnrelatedRunningScenario {
  gate: Awaited<ReturnType<typeof gateNextAgentMessage>>;
  agent: Awaited<ReturnType<typeof seedMockAgentWorkspace>>;
}

const test = baseTest.extend<{
  submissionScenario: SubmissionScenario;
  draftCreateScenario: DraftCreateScenario;
  rejectionScenario: RejectionScenario;
  unrelatedRunningScenario: UnrelatedRunningScenario;
}>({
  submissionScenario: async ({ page }, provide, testInfo) => {
    await page.setViewportSize({ width: 1280, height: 960 });
    const workspace = await seedWorkspace({
      repoPrefix: `message-submission-layout-${testInfo.workerIndex}-`,
    });
    try {
      const agent = await createSettledMockAgent(workspace, "Message submission layout regression");
      await appendSettledTimelineTurns(workspace.connection, agent, 80);
      const image = await createSmallAssistantPng(workspace, {
        alt: "Existing timeline image",
        fileName: "existing-timeline.png",
      });
      await emitSettledAssistantImage(workspace.connection, agent, image);
      await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.id });
      await expectComposerVisible(page);
      await expectAgentIdle(page);
      const oldestPrompt = "image-history-turn-0: emit 1 coalesced agent stream updates";
      await scrollTimelineUntilOlderHistoryIsReachable(page, oldestPrompt);
      await scrollTimelineToNewestLoadedEdge(page);
      await expectAssistantImageRendered(page, image);
      await provide({
        existingPrompt:
          "Emit settled assistant image Markdown: ![Existing timeline image](existing-timeline.png)",
      });
    } finally {
      await workspace.cleanup();
    }
  },
  draftCreateScenario: async ({ page }, provide, testInfo) => {
    const agentCreatedDelay = await delayBrowserAgentCreatedStatus(page);
    const workspace = await seedWorkspace({
      repoPrefix: `message-create-handoff-${testInfo.workerIndex}-`,
    });
    await provide({ workspaceId: workspace.workspaceId, agentCreatedDelay });
    agentCreatedDelay.release();
    await workspace.cleanup();
  },
  rejectionScenario: async ({ page }, provide, testInfo) => {
    const errorMessage = "Requested mock prompt rejection";
    const agent = await seedMockAgentWorkspace({
      repoPrefix: `message-rejection-${testInfo.workerIndex}-`,
      title: "Message rejection regression",
      model: "ten-second-stream",
      featureValues: { mockPromptRejections: 1 },
    });
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await expectAgentIdle(page);
    await provide({ errorMessage });
    await agent.cleanup();
  },
  unrelatedRunningScenario: async ({ page }, provide, testInfo) => {
    const gate = await gateNextAgentMessage(page);
    const agent = await seedMockAgentWorkspace({
      repoPrefix: `unrelated-running-${testInfo.workerIndex}-`,
      title: "Unrelated running transition",
      model: "one-minute-stream",
    });
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await expectAgentIdle(page);
    await provide({ gate, agent });
    await agent.cleanup();
  },
});

async function submitMessageWithImage(page: Page, prompt: string): Promise<Locator> {
  await attachImageFromMenu(page, IMAGE);
  await expectAttachmentPill(page, "composer-image-attachment-pill");
  const composer = page.getByRole("textbox", { name: "Message agent..." }).first();
  await composer.fill(prompt);
  await composer.press("Enter");
  const nextFrame = await composer.evaluate(
    (composerElement, submittedPrompt) =>
      new Promise<{
        rowPresent: boolean;
        workingPresent: boolean;
        composerValue: string | null;
        attachmentPresent: boolean;
      }>((resolve) => {
        requestAnimationFrame(() => {
          const rows = Array.from(document.querySelectorAll('[data-testid="user-message"]'));
          const composerInput = composerElement as HTMLInputElement | HTMLTextAreaElement;
          resolve({
            rowPresent: rows.some((row) => row.textContent?.includes(submittedPrompt)),
            workingPresent: Boolean(
              document.querySelector('[data-testid="turn-working-indicator"]'),
            ),
            composerValue: composerInput.value,
            attachmentPresent: Boolean(
              document.querySelector('[data-testid="composer-image-attachment-pill"]'),
            ),
          });
        });
      }),
    prompt,
  );
  expect(nextFrame).toEqual({
    rowPresent: true,
    workingPresent: true,
    composerValue: "",
    attachmentPresent: false,
  });
  return page.getByTestId("user-message").filter({ hasText: prompt }).last();
}

async function submitImageOnlyMessage(page: Page): Promise<Locator> {
  await attachImageFromMenu(page, IMAGE);
  await expectAttachmentPill(page, "composer-image-attachment-pill");
  await page.getByRole("textbox", { name: "Message agent..." }).first().press("Enter");
  const userMessage = page.getByTestId("user-message").last();
  await expect(userMessage).toBeVisible();
  await expect(userMessage.getByRole("button", { name: "Open image attachment" })).toBeVisible();
  return userMessage;
}

async function expectPendingSubmission(page: Page, userMessage: Locator): Promise<void> {
  await expect(userMessage).toBeVisible();
  await expect(page.getByTestId("turn-working-indicator")).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Message agent..." }).first()).toHaveValue("");
  await expect(page.getByTestId("composer-image-attachment-pill")).toHaveCount(0);
  await expect(userMessage.getByTestId("user-message-timestamp")).toBeAttached();
  await expect(userMessage.getByTestId("user-message-trailing-row")).toHaveCSS("opacity", "0");
  await expect(userMessage).toHaveAttribute("aria-busy", "true");
  await expect(userMessage.getByRole("button", { name: "Open image attachment" })).toBeVisible();
}

async function beginTimelineRowStabilityCheck(
  page: Page,
  timelineRow: Locator,
): Promise<() => Promise<void>> {
  await expect(timelineRow).toBeVisible();
  await timelineRow.evaluate((initialRow) => {
    const state = {
      active: true,
      lastTop: initialRow.getBoundingClientRect().top,
      largestDownwardShift: 0,
      sawMissing: false,
    };
    const windowState = window as unknown as Record<string, unknown>;
    windowState.__messageSubmissionTimelineRowStability = state;
    const checkFrame = () => {
      if (!state.active) return;
      if (!initialRow.isConnected) {
        state.sawMissing = true;
        requestAnimationFrame(checkFrame);
        return;
      }
      const top = initialRow.getBoundingClientRect().top;
      state.largestDownwardShift = Math.max(state.largestDownwardShift, top - state.lastTop);
      state.lastTop = top;
      requestAnimationFrame(checkFrame);
    };
    requestAnimationFrame(checkFrame);
  });

  return async () => {
    const result = await page.evaluate(() => {
      const windowState = window as unknown as Record<string, unknown>;
      const state = windowState.__messageSubmissionTimelineRowStability as
        | { active: boolean; largestDownwardShift: number; sawMissing: boolean }
        | undefined;
      if (!state) throw new Error("Timeline-row stability check was not started");
      state.active = false;
      delete windowState.__messageSubmissionTimelineRowStability;
      return { largestDownwardShift: state.largestDownwardShift, sawMissing: state.sawMissing };
    });
    expect(result.sawMissing).toBe(false);
    expect(result.largestDownwardShift).toBeLessThanOrEqual(2);
  };
}

async function submitMessageThatWillBeRejected(page: Page, prompt: string): Promise<void> {
  await attachImageFromMenu(page, IMAGE);
  await expectAttachmentPill(page, "composer-image-attachment-pill");
  const composer = page.getByRole("textbox", { name: "Message agent..." }).first();
  await composer.fill(prompt);
  await composer.press("Enter");
}

async function expectRejectedSubmissionRestored(
  page: Page,
  input: { prompt: string; errorMessage: string; preservesActiveTurn?: boolean },
): Promise<void> {
  await expect(page.getByRole("alert").filter({ hasText: input.errorMessage })).toBeVisible({
    timeout: 30_000,
  });
  await expectComposerDraft(page, input.prompt);
  await expectComposerEditable(page);
  await expectAttachmentPill(page, "composer-image-attachment-pill");
  await expect(page.getByTestId("user-message").filter({ hasText: input.prompt })).toHaveCount(0);
  if (input.preservesActiveTurn) {
    await expect(page.getByTestId("turn-working-indicator")).toBeVisible();
    return;
  }
  await expect(page.getByRole("button", { name: "Send message" })).toBeEnabled();
  await expect(page.getByTestId("turn-working-indicator")).toHaveCount(0);
}

async function retryRestoredSubmission(page: Page, prompt: string): Promise<void> {
  await page.getByRole("textbox", { name: "Message agent..." }).first().press("Enter");
  const userMessage = page.getByTestId("user-message").filter({ hasText: prompt });
  await expect(userMessage).toHaveCount(1);
  await expect(userMessage).toHaveAttribute("aria-busy", "false", { timeout: 30_000 });
  await expect(userMessage.getByRole("button", { name: "Open image attachment" })).toBeVisible();
  await expect(page.getByTestId("composer-image-attachment-pill")).toHaveCount(0);
}

async function configureSteerInSettings(page: Page): Promise<void> {
  const modifier = process.platform === "darwin" ? "Meta" : "Control";
  await page.keyboard.press(`${modifier}+Comma`);
  await expect(page).toHaveURL(/\/settings\/general$/);
  await selectSteerInSettings(page);
}

async function selectSteerInSettings(page: Page): Promise<void> {
  await selectSendBehaviorInSettings(page, "Steer", "steer");
}

/** Steer is the default, so the interrupt path only gets exercised by opting back into it. */
async function configureInterruptInSettings(page: Page): Promise<void> {
  const modifier = process.platform === "darwin" ? "Meta" : "Control";
  await page.keyboard.press(`${modifier}+Comma`);
  await expect(page).toHaveURL(/\/settings\/general$/);
  await selectSendBehaviorInSettings(page, "Interrupt", "interrupt");
}

async function selectSendBehaviorInSettings(
  page: Page,
  behaviorLabel: string,
  stored: string,
): Promise<void> {
  await openSettingsSection(page, "chat");
  const trigger = page.getByRole("combobox", { name: /^Default send: / });
  // Steer is the default: re-selecting the current value fires no change and writes nothing,
  // so waiting for a localStorage write would time out. The behavior is already in effect.
  if ((await trigger.getAttribute("aria-label")) === `Default send: ${behaviorLabel}`) return;
  await trigger.click();
  await page.getByRole("option", { name: behaviorLabel, exact: true }).click();
  await expect
    .poll(async () => {
      const raw = await page.evaluate(() => localStorage.getItem("@byspace:app-settings"));
      return raw ? (JSON.parse(raw) as { sendBehavior?: unknown }).sendBehavior : null;
    })
    .toBe(stored);
}

async function replaySteeredSleepTurnInBrowser(
  page: Page,
  testInfo: { workerIndex: number },
  shape: "claude" | "codex",
): Promise<void> {
  const gate = await installDaemonWebSocketGate(page);
  gate.holdNextShellToolCall("completed");
  await gotoAppShell(page);
  await openSettings(page);
  await selectSteerInSettings(page);
  const agent = await startRunningMockAgent(page, {
    prefix: `steer-replay-${shape}-${testInfo.workerIndex}-`,
    model: "ten-second-stream",
    prompt: `Replay a ${shape}-shaped foreground shell tool call while the user steers this turn.`,
  });
  try {
    await expect(page.getByTestId("tool-call-badge").last()).toBeVisible({ timeout: 30_000 });
    await expectComposerVisible(page);
    await submitMessage(page, "hello");

    await expect(page.getByText("hello", { exact: true })).toHaveCount(1);
    await expect(page.getByText(/^Worked for/)).toHaveCount(0);
    await expectInFlightForkAvailable(page);

    await gate.waitForHeldServerMessage();
    gate.releaseHeldServerMessage();
    await agent.connection.agent.waitForFinish(agent.agentId, 30_000);

    await expect(page.getByText("hello", { exact: true })).toHaveCount(1);
    await expect(page.getByText(/^Worked for/)).toHaveCount(1);
    await expect(page.getByRole("button", { name: "Fork chat" }).last()).toBeVisible();
  } finally {
    gate.restore();
    await agent.cleanup();
  }
}

async function queueMessage(page: Page, prompt: string): Promise<void> {
  await fillComposerDraft(page, prompt);
  await sendDraftToQueue(page);
}

async function expectQueuedSendFailuresRestored(page: Page, prompts: string[]): Promise<void> {
  await expect(page.getByRole("button", { name: "Send queued message now" })).toHaveCount(
    prompts.length,
  );
  for (const prompt of prompts) {
    await expect(page.getByTestId("user-message").filter({ hasText: prompt })).toHaveCount(0);
  }
}

async function expectFailedSubmissionRestored(page: Page, prompt: string): Promise<void> {
  await expectComposerDraft(page, prompt);
  await expectComposerEditable(page);
  await expect(page.getByTestId("user-message").filter({ hasText: prompt })).toHaveCount(0);
}

async function expectInterruptedTurnOrderAfterReconnect(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const gate = await installDaemonWebSocketGate(page);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: `submission-reconnect-${testInfo.workerIndex}-`,
    title: "Submission reconnect ordering",
    model: "ten-second-stream",
  });
  const prompt = "Keep this prompt before its response.";
  try {
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await agent.connection.agent.sendAgentMessage(
      agent.agentId,
      "Start the turn that will be interrupted.",
    );
    await expect(page.getByRole("button", { name: /stop|cancel/i }).first()).toBeVisible();
    await expect(page.getByText("Cycle 1", { exact: true })).toBeVisible();
    await queueMessage(page, prompt);
    gate.setAgentStreamSuppressed(true);
    await page.getByRole("button", { name: "Send queued message now" }).click();
    const promptRow = page.getByTestId("user-message").filter({ hasText: prompt });
    await gate.waitForServerMessage("agent.queue.promote.response");
    await gate.drop();
    await agent.connection.agent.waitForFinish(agent.agentId, 30_000);
    gate.setAgentStreamSuppressed(false);
    gate.forceNextTimelineEpochReset();
    gate.restoreFresh();
    await gate.waitForServerMessage("agent.timeline.get.response", 2);
    const response = page.getByText("(end of synthetic stream)", { exact: true }).last();
    await expect(promptRow).toBeVisible();
    await expect(response).toBeVisible();
    await expectRenderedBefore(promptRow, response);
  } finally {
    gate.restore();
    await agent.cleanup();
  }
}

async function expectHiddenStreamingSubmissionOrderAfterWorkspaceEviction(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const subscriptions = observeTimelineSubscriptions(page);
  const gate = await installDaemonWebSocketGate(page);
  const target = await seedMockAgentWorkspace({
    repoPrefix: `submission-hidden-stream-${testInfo.workerIndex}-`,
    title: "Hidden streaming submission",
    model: "ten-second-stream",
  });
  const evictionAgents = await Promise.all(
    Array.from({ length: WORKSPACE_DECK_MAX_MOUNTED_WORKSPACES }, (_unused, index) =>
      seedMockAgentWorkspace({
        repoPrefix: `submission-workspace-eviction-${testInfo.workerIndex}-${index}-`,
        title: `Workspace eviction ${index + 1}`,
      }),
    ),
  );
  const prompt = "Keep this hidden image prompt before its streaming output.";
  const targetDeckEntry = workspaceDeckEntryLocator(page, getServerId(), target.workspaceId);

  try {
    await openAgentRoute(page, target);
    await expectComposerVisible(page);
    await subscriptions.waitForSubscribedAgents([target.agentId]);

    const userMessageCount = gate.getAgentStreamItemCount("user_message");
    gate.setAgentStreamSuppressed(true);
    const promptRow = await submitMessageWithImage(page, prompt);
    await gate.waitForAgentStreamItem("user_message", userMessageCount + 1);

    for (const evictionAgent of evictionAgents) {
      await openAgentRoute(page, evictionAgent);
      await expectComposerVisible(page);
    }
    await expect(targetDeckEntry).toHaveCount(0);
    await subscriptions.waitForSubscribedAgents([
      evictionAgents[WORKSPACE_DECK_MAX_MOUNTED_WORKSPACES - 1]!.agentId,
    ]);
    gate.setAgentStreamSuppressed(false);

    await target.connection.agent.waitForFinish(target.agentId, 30_000);
    const requestsBeforeReturn = rememberTimelineRequestCounts(gate);
    await waitForWorkspaceInSidebar(page, {
      serverId: getServerId(),
      workspaceId: target.workspaceId,
    });
    await openAgentRoute(page, target);
    await expectComposerVisible(page);
    await subscriptions.waitForSubscribedAgents([target.agentId]);

    const response = page.getByText("(end of synthetic stream)", { exact: true }).last();
    await expect(promptRow).toBeVisible();
    await expect(response).toBeVisible();
    await expectRenderedBefore(promptRow, response);
    expectResumeOverflowFallsBackToOneTail(gate, requestsBeforeReturn);
  } finally {
    gate.setAgentStreamSuppressed(false);
    gate.restore();
    await Promise.all([...evictionAgents.map((agent) => agent.cleanup()), target.cleanup()]);
  }
}

async function expectCompletedSubmissionClearsAfterMissedRunningTransition(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const gate = await installDaemonWebSocketGate(page);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: `submission-missed-running-${testInfo.workerIndex}-`,
    title: "Submission missed running transition",
    model: "ten-second-stream",
  });
  try {
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await expectAgentIdle(page);
    gate.holdNextConnectionRequest("agent.message.send.request");
    const userMessage = await submitImageOnlyMessage(page);
    await gate.waitForHeldConnectionRequest();
    gate.setServerMessageSuppressed("agent_update", true);
    gate.releaseHeldConnectionRequest();
    await gate.waitForServerMessage("agent.message.send.response");
    await expect(userMessage).toHaveAttribute("aria-busy", "false");
    await gate.drop();
    await agent.connection.agent.waitForFinish(agent.agentId, 30_000);
    gate.setServerMessageSuppressed("agent_update", false);
    gate.restoreFresh();
    await gate.waitForServerMessage("agent.timeline.get.response", 2);
    await expect(page.getByText("(end of synthetic stream)", { exact: true }).last()).toBeVisible();
    await expect(page.getByTestId("turn-working-indicator")).toHaveCount(0);
    await expect(userMessage).toHaveAttribute("aria-busy", "false");
  } finally {
    gate.restore();
    await agent.cleanup();
  }
}

async function expectProviderAcknowledgementBeforeRpcAcceptanceSettlesSubmission(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const gate = await installDaemonWebSocketGate(page);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: `submission-ack-before-rpc-${testInfo.workerIndex}-`,
    title: "Submission acknowledgement before RPC",
    model: "ten-second-stream",
  });
  const prompt = "Settle this provider-acknowledged submission.";
  try {
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await expectAgentIdle(page);
    gate.setServerMessageSuppressed("agent_update", true);
    gate.holdNextServerMessage("agent.message.send.response");
    const userMessage = await submitMessageWithImage(page, prompt);
    await gate.waitForHeldServerMessage();
    await gate.waitForAgentStreamItem("user_message");
    await gate.waitForAgentStreamEvent("turn_started");
    gate.releaseHeldServerMessage();
    await expect(userMessage).toHaveAttribute("aria-busy", "false");
    await gate.drop();
    await expectInlineWorkingIndicator(page);
    await expect(userMessage).toHaveAttribute("aria-busy", "false");

    await agent.connection.agent.waitForFinish(agent.agentId, 30_000);
    gate.setServerMessageSuppressed("agent_update", false);
    gate.restoreFresh();
    await expectVisibleAgentSurfacesIdle(page);
    await expect(userMessage).toHaveAttribute("aria-busy", "false");
  } finally {
    gate.restore();
    await agent.cleanup();
  }
}

async function expectLegacyAssistantStartsAfterInterruptedPrompt(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const gate = await installDaemonWebSocketGate(page);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: `submission-legacy-assistant-${testInfo.workerIndex}-`,
    title: "Legacy assistant interrupt boundary",
    model: "ten-second-stream",
  });
  const prompt = "Start the replacement answer after this prompt.";
  try {
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await agent.connection.agent.sendAgentMessage(agent.agentId, "Start the interrupted answer.");
    await expect(page.getByText("Cycle 1", { exact: true })).toBeVisible();
    await queueMessage(page, prompt);
    gate.setAssistantMessageIdsStripped(true);
    gate.setAgentStreamEventSuppressed("turn_canceled", true);
    await page.getByRole("button", { name: "Send queued message now" }).click();
    const promptRow = page.getByTestId("user-message").filter({ hasText: prompt });
    const replacementAnswer = page.getByText("(end of synthetic stream)", { exact: true }).last();
    await expect(promptRow).toBeVisible();
    await expect(replacementAnswer).toBeVisible({ timeout: 30_000 });
    await expectRenderedBefore(promptRow, replacementAnswer);
  } finally {
    gate.setAssistantMessageIdsStripped(false);
    gate.setAgentStreamEventSuppressed("turn_canceled", false);
    await agent.cleanup();
  }
}

async function expectStaleCanonicalPagePreservesNewerLiveOutput(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const gate = await installDaemonWebSocketGate(page);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: `submission-stale-canonical-${testInfo.workerIndex}-`,
    title: "Stale canonical page race",
    model: "one-minute-stream",
  });
  try {
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await agent.connection.agent.sendAgentMessage(
      agent.agentId,
      "End the snapshot at a tool call.",
    );
    await awaitToolCall(page, "read");
    await page
      .getByRole("button", { name: /stop|cancel/i })
      .first()
      .click();
    await expectAgentIdle(page);

    gate.holdNextServerMessage("agent.timeline.get.response");
    gate.requestTimelineTail(agent.agentId);
    await gate.waitForHeldServerMessage();
    gate.truncateHeldTimelineAfterLast("tool_call");
    expect(gate.getHeldTimelineLastItemType()).toBe("tool_call");

    const nextPrompt = "Stream after the stale snapshot.";
    await agent.connection.agent.sendAgentMessage(agent.agentId, nextPrompt);
    const nextPromptRow = page.getByTestId("user-message").filter({ hasText: nextPrompt });
    const liveAssistant = nextPromptRow.locator(
      'xpath=following::*[@data-testid="assistant-message"][1]',
    );
    await expect(nextPromptRow).toBeVisible();
    await expect(liveAssistant).toContainText("Cycle 1");
    gate.releaseHeldServerMessage();
    await expect(liveAssistant).toContainText("Cycle 1");
  } finally {
    await agent.cleanup();
  }
}

async function expectCanonicalOrderWinsAcrossOverlappingConnections(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const gate = await installDaemonWebSocketGate(page);
  const agent = await seedMockAgentWorkspace({
    repoPrefix: `submission-cross-client-order-${testInfo.workerIndex}-`,
    title: "Cross-client submission order",
    model: "ten-second-stream",
  });
  const localPrompt = "Send this after the other client turn.";
  const remotePrompt = "Commit this other client turn first.";
  try {
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await expectAgentIdle(page);
    gate.holdNextConnectionRequest("agent.message.send.request");
    const localRow = await submitMessageWithImage(page, localPrompt);
    await gate.waitForHeldConnectionRequest();

    await agent.connection.agent.sendAgentMessage(agent.agentId, remotePrompt);
    await agent.connection.agent.waitForFinish(agent.agentId, 30_000);
    const remoteRow = page.getByTestId("user-message").filter({ hasText: remotePrompt });
    await expect(remoteRow).toBeVisible();

    const userMessageCount = gate.getAgentStreamItemCount("user_message");
    gate.releaseHeldConnectionRequest();
    await gate.waitForAgentStreamItem("user_message", userMessageCount + 1);
    await expect(localRow).toHaveAttribute("aria-busy", "false");
    await expect(localRow.getByRole("button", { name: "Open image attachment" })).toBeVisible();
    await expect
      .poll(async () => {
        const localElement = await localRow.elementHandle();
        if (!localElement) return false;
        return remoteRow.evaluate(
          (remoteElement, localNode) =>
            Boolean(
              remoteElement.compareDocumentPosition(localNode) & Node.DOCUMENT_POSITION_FOLLOWING,
            ),
          localElement,
        );
      })
      .toBe(true);
  } finally {
    gate.restore();
    await agent.cleanup();
  }
}

async function expectDaemonHandledSubmissionSurvivesReload(
  page: Page,
  testInfo: { workerIndex: number },
): Promise<void> {
  const agent = await seedMockAgentWorkspace({
    repoPrefix: `daemon-handled-submission-${testInfo.workerIndex}-`,
    title: "Daemon-handled submission",
  });
  const prompt = "/mock handled-command";
  try {
    await openAgentRoute(page, { workspaceId: agent.workspaceId, agentId: agent.agentId });
    await expectComposerVisible(page);
    await expectAgentIdle(page);
    await submitMessage(page, prompt);
    const command = page.getByTestId("user-message").filter({ hasText: prompt });
    await expect(command).toHaveAttribute("aria-busy", "false");
    await expect(page.getByText("Mock command handled", { exact: true })).toBeVisible();
    await expect(page.getByTestId("turn-working-indicator")).toHaveCount(0);

    await page.reload();
    await expectComposerVisible(page);
    await expect(command).toBeVisible();
    await expect(command).toHaveAttribute("aria-busy", "false");
    await expect(page.getByText("Mock command handled", { exact: true })).toBeVisible();
    await expect(page.getByTestId("turn-working-indicator")).toHaveCount(0);
  } finally {
    await agent.cleanup();
  }
}

async function expectRenderedBefore(first: Locator, second: Locator): Promise<void> {
  const secondElement = await second.elementHandle();
  if (!secondElement) throw new Error("Expected the second timeline item to be rendered");
  expect(
    await first.evaluate(
      (firstElement, secondNode) =>
        Boolean(
          firstElement.compareDocumentPosition(secondNode) & Node.DOCUMENT_POSITION_FOLLOWING,
        ),
      secondElement,
    ),
  ).toBe(true);
}

async function openWorkspaceDraft(page: Page, workspaceId: string): Promise<void> {
  await page.goto(buildHostWorkspaceRoute(getServerId(), workspaceId));
  await waitForWorkspaceTabsVisible(page);
  await createAgentTabFromMenu(page);
  await expectComposerVisible(page);
}

async function expectCreatedAgentHandoff(
  page: Page,
  prompt: string,
  userMessage: Locator,
): Promise<void> {
  await expect(page.getByTestId("turn-working-indicator")).toBeVisible();
  await expect(page.getByTestId(/^workspace-tab-agent_/).first()).toBeVisible({ timeout: 30_000 });
  await expect(userMessage).toHaveAttribute("aria-busy", "false", { timeout: 30_000 });
  await expect(page.getByTestId("turn-working-indicator")).toBeVisible();
  await expect(page.getByTestId("user-message").filter({ hasText: prompt })).toHaveCount(1);
  await expect(userMessage.getByRole("button", { name: "Open image attachment" })).toBeVisible();
}

interface DraftCreatePendingSubmission {
  prompt: string;
  userMessage: Locator;
}

async function beginDraftCreateSubmission(
  page: Page,
  scenario: DraftCreateScenario,
): Promise<DraftCreatePendingSubmission> {
  await openWorkspaceDraft(page, scenario.workspaceId);
  await selectModel(page, "one-minute-stream");
  const prompt = "Keep this row through create handoff.";
  const userMessage = await submitMessageWithImage(page, prompt);
  await scenario.agentCreatedDelay.waitForCreateRequest();
  await scenario.agentCreatedDelay.waitForDelayedCreatedStatus();
  await expectPendingSubmission(page, userMessage);
  return { prompt, userMessage };
}

async function completeDraftCreateSubmission(
  page: Page,
  scenario: DraftCreateScenario,
  pending: DraftCreatePendingSubmission,
): Promise<void> {
  scenario.agentCreatedDelay.release();
  await expectCreatedAgentHandoff(page, pending.prompt, pending.userMessage);
}

test.describe("Agent message submission", () => {
  // Each test seeds its own workspace and gate state, so the file's tests can use the shard's
  // second worker (and be spread across shards) instead of serializing behind one file.
  test.describe.configure({ mode: "parallel" });

  test("keeps the draft when submitting before the workspace provider catalog arrives", async ({
    page,
  }, testInfo) => {
    const gate = await installDaemonWebSocketGate(page);
    const catalogs = gate.deferServerReplies("provider.snapshot.get.response");
    gate.setServerMessageSuppressed("providers_snapshot_update", true);
    const workspace = await seedWorkspace({
      repoPrefix: `draft-provider-loading-${testInfo.workerIndex}-`,
    });
    const prompt = "Send after the catalog is ready.";
    try {
      await openWorkspaceDraft(page, workspace.workspaceId);
      await expect.poll(catalogs.count).toBeGreaterThan(0);
      await fillComposerDraft(page, prompt);
      await composerLocator(page).press("Enter");
      await expect(
        page.getByText("Model defaults are still loading", { exact: true }).first(),
      ).toBeVisible();
      await expect(page.getByText("No available providers on the selected host")).toHaveCount(0);
      await expectComposerDraft(page, prompt);
      gate.setServerMessageSuppressed("providers_snapshot_update", false);
      catalogs.release();
      await selectModel(page, "one-minute-stream");
      await composerLocator(page).press("Enter");
      await expect(page.getByTestId("user-message").filter({ hasText: prompt })).toHaveCount(1);
      await expect(page.getByTestId(/^workspace-tab-agent_/).first()).toBeVisible();
    } finally {
      await workspace.cleanup();
    }
  });

  test("settles an immediately interrupted first prompt", async ({ page }, testInfo) => {
    const workspace = await seedWorkspace({
      repoPrefix: `submission-immediate-interrupt-${testInfo.workerIndex}-`,
    });
    const prompt = "Withhold synthetic user message until interrupted.";
    try {
      await openWorkspaceDraft(page, workspace.workspaceId);
      await selectModel(page, "one-minute-stream");

      await submitMessage(page, prompt);
      await expectAgentReadyToInterrupt(page);
      await page.getByRole("button", { name: "Stop agent", exact: true }).click();

      const submittedPrompt = page.getByTestId("user-message").filter({ hasText: prompt });
      await expect(submittedPrompt).toHaveCount(1);
      await expect(submittedPrompt).toHaveAttribute("aria-busy", "false", { timeout: 30_000 });
      await expect(page.getByText("(end of synthetic stream)", { exact: true })).toHaveCount(0);
      await expectVisibleAgentSurfacesIdle(page);
      await expectComposerEditable(page);

      await page.reload();
      await expect(submittedPrompt).toHaveCount(1);
      await expect(submittedPrompt).toHaveAttribute("aria-busy", "false");
      await expectVisibleAgentSurfacesIdle(page);
      await expectComposerEditable(page);
    } finally {
      await workspace.cleanup();
    }
  });

  test("keeps one canonical prompt when the provider echoes before accepting", async ({
    page,
  }, testInfo) => {
    const workspace = await seedWorkspace({
      repoPrefix: `submission-echo-before-accept-${testInfo.workerIndex}-`,
    });
    const prompt = "Emit synthetic user message before accepting turn.";
    try {
      await openWorkspaceDraft(page, workspace.workspaceId);
      await selectModel(page, "one-minute-stream");

      await submitMessage(page, prompt);
      await expectAgentReadyToInterrupt(page);
      await page.getByRole("button", { name: "Stop agent", exact: true }).click();
      await expectVisibleAgentSurfacesIdle(page);

      await page.reload();
      const submittedPrompt = page.getByTestId("user-message").filter({ hasText: prompt });
      await expect(submittedPrompt).toHaveCount(1);
      await expect(submittedPrompt).toHaveAttribute("aria-busy", "false");
      await expectVisibleAgentSurfacesIdle(page);
    } finally {
      await workspace.cleanup();
    }
  });

  test("enriches a visible prompt when the provider identity arrives later", async ({
    page,
  }, testInfo) => {
    const workspace = await seedWorkspace({
      repoPrefix: `submission-late-provider-identity-${testInfo.workerIndex}-`,
    });
    const prompt = "Delay synthetic user message by 2000ms.";
    try {
      await openWorkspaceDraft(page, workspace.workspaceId);
      await selectModel(page, "one-minute-stream");

      await submitMessage(page, prompt);
      const submittedPrompt = page.getByTestId("user-message").filter({ hasText: prompt });
      await expect(submittedPrompt).toHaveAttribute("aria-busy", "false", { timeout: 30_000 });
      const marker = `late-provider-identity-${Date.now()}`;
      await submittedPrompt.evaluate((element, value) => {
        element.dataset.lateProviderIdentity = value;
      }, marker);

      await submittedPrompt.hover();
      await expect(submittedPrompt.getByTestId("rewind-menu-trigger")).toBeVisible({
        timeout: 5_000,
      });
      await expect(page.locator(`[data-late-provider-identity="${marker}"]`)).toBeVisible();
      await page.getByRole("button", { name: "Stop agent", exact: true }).click();
      await expectVisibleAgentSurfacesIdle(page);
    } finally {
      await workspace.cleanup();
    }
  });

  test("keeps one prompt when its provider echo crosses the bounded tail", async ({
    page,
  }, testInfo) => {
    const workspace = await seedWorkspace({
      repoPrefix: `submission-echo-past-tail-${testInfo.workerIndex}-`,
    });
    const prompt = "Emit 205 assistant messages before synthetic user message.";
    try {
      await openWorkspaceDraft(page, workspace.workspaceId);
      await selectModel(page, "one-minute-stream");

      await submitMessage(page, prompt);
      const submittedPrompt = page.getByTestId("user-message").filter({ hasText: prompt });
      await expect(submittedPrompt).toHaveAttribute("aria-busy", "false", { timeout: 30_000 });
      await expectVisibleAgentSurfacesIdle(page);
      await page.reload();

      await expect(submittedPrompt).toHaveCount(0);
      await scrollTimelineUntilOlderHistoryIsReachable(page, prompt);
      await expect(submittedPrompt).toHaveCount(1);
      await expect(submittedPrompt).toHaveAttribute("aria-busy", "false");
    } finally {
      await workspace.cleanup();
    }
  });

  test("keeps one Stop action while submitting into a running agent", async ({ page }) => {
    const gate = await installDaemonWebSocketGate(page);
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "submission-running-action-",
      title: "Running submission action",
      model: "one-minute-stream",
    });
    try {
      await openAgentRoute(page, agent);
      await expectComposerVisible(page);
      await submitMessage(page, "Keep running while the next prompt is submitted.");
      await expectAgentReadyToInterrupt(page);

      gate.holdNextConnectionRequest("agent.message.send.request");
      await fillComposerDraft(page, "Replace the running turn without duplicating its action.");
      await expect(page.getByRole("button", { name: "Send and steer", exact: true })).toHaveCount(
        1,
      );
      await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
      await expect(page.getByRole("button", { name: "Interrupt agent", exact: true })).toHaveCount(
        0,
      );
      await composerLocator(page).press("Enter");
      await gate.waitForHeldConnectionRequest();

      await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(1);
      await expect(page.getByRole("button", { name: "Interrupt agent", exact: true })).toHaveCount(
        0,
      );

      gate.releaseHeldConnectionRequest();
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("a lost acknowledgement is reconciled after reload without resending", async ({ page }) => {
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "ack-reload-",
      title: "Lost acknowledgement",
    });
    const gate = await installDaemonWebSocketGate(page);
    const prompt = "Only one dispatch despite the missing reply";
    try {
      await openAgentRoute(page, agent);
      await expectAgentIdle(page);
      gate.holdNextServerMessage("agent.message.send.response");
      await submitMessage(page, prompt);
      await gate.waitForHeldServerMessage("agent.message.send.response");
      await page.reload();
      await expectComposerVisible(page);
      await gate.waitForServerMessage("agent.message.get_delivery.response");
      await expect(page.getByRole("alert").filter({ hasText: prompt })).toHaveCount(0);
      await expect(page.getByText(prompt, { exact: true })).toHaveCount(1);
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(1);
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("opens an interrupted send in a fresh tab for manual recovery and keeps its original identity", async ({
    page,
  }) => {
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "manual-recovery-",
      title: "Manual recovery",
    });
    const first = await installDaemonWebSocketGate(page);
    const replacement = await page.context().newPage();
    const next = await installDaemonWebSocketGate(replacement);
    const prompt = "Restore an interrupted prompt only on request";
    try {
      await openAgentRoute(page, agent);
      await expectAgentIdle(page);
      first.holdNextConnectionRequest("agent.message.send.request");
      await submitMessage(page, prompt);
      await first.waitForHeldConnectionRequest();
      const [sent] = first.getConnectionRequests("agent.message.send.request");
      await page.close();
      await openAgentRoute(replacement, agent);
      await expectAgentIdle(replacement);
      const alert = replacement.getByRole("alert").filter({ hasText: prompt });
      await expect(alert).toContainText("Delivery unconfirmed");
      await next.waitForServerMessage("agent.message.get_delivery.response");
      expect(next.getConnectionRequests("agent.message.send.request")).toHaveLength(0);
      await alert.getByRole("button", { name: "Retry", exact: true }).click();
      await next.waitForServerMessage("agent.message.send.response");
      await expect(alert).toHaveCount(0);
      expect(sent.messageId).toBeTruthy();
      expect(
        next.getConnectionRequests("agent.message.send.request").map((item) => item.messageId),
      ).toEqual([sent.messageId]);
    } finally {
      first.restore();
      next.restore();
      await replacement.close();
      await agent.cleanup();
    }
  });

  test("an unconfirmed send survives reload without automatically repeating the prompt", async ({
    page,
  }) => {
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "unconfirmed-reload-",
      title: "Unconfirmed send",
    });
    const gate = await installDaemonWebSocketGate(page);
    try {
      await openAgentRoute(page, agent);
      await expectAgentIdle(page);
      gate.holdNextConnectionRequest("agent.message.send.request");
      await submitMessage(page, "Check this only once");
      await gate.waitForHeldConnectionRequest();
      await page.reload();
      await expectComposerVisible(page);
      const alert = page.getByRole("alert").filter({ hasText: "Check this only once" });
      await expect(alert).toContainText("Delivery unconfirmed");
      await alert.getByRole("button", { name: "Dismiss", exact: true }).click();
      await page.reload();
      await expectComposerVisible(page);
      await expect(alert).toHaveCount(0);
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(1);
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("restores the queue after reload and lets the user withdraw without overwriting a draft", async ({
    page,
  }) => {
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "queue-reload-",
      title: "Queue reload",
      model: "one-minute-stream",
    });
    const gate = await installDaemonWebSocketGate(page);
    try {
      await openAgentRoute(page, agent);
      await expectComposerVisible(page);
      // Keep the queue blocked through the whole reload even on a busy runner.
      await submitMessage(page, "Withhold synthetic user message until interrupted.");
      await expectRunningAgentChrome(page, "Queue reload");
      await queueMessage(page, "Withdraw this message");
      await fillComposerDraft(page, "Keep my draft");
      await page.reload();
      await expectComposerDraft(page, "Keep my draft");
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(1);
      await expect(
        page.getByRole("button", { name: "Send queued message now", exact: true }),
      ).toBeVisible();
      await expect(page.getByText("Withdraw this message", { exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Remove queued message", exact: true }).click();
      await expect(page.getByText("Withdraw this message", { exact: true })).toHaveCount(0);
      await expectComposerDraft(page, "Keep my draft");
      await page.reload();
      await expectComposerDraft(page, "Keep my draft");
      await expect(page.getByRole("button", { name: "Send queued message now" })).toHaveCount(0);
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(1);
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("makes the next queued turn interruptible after cancellation settles", async ({ page }) => {
    const title = "Queued turn after interrupt";
    const secondPrompt = "Run the queued turn after interruption.";
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "submission-queued-after-interrupt-",
      title,
      model: "one-minute-stream",
    });
    try {
      const gate = await installDaemonWebSocketGate(page);
      await openAgentRoute(page, agent);
      await expectComposerVisible(page);
      // Agent activity can reach the browser before the send acknowledgement.
      gate.holdNextServerMessage("agent.message.send.response");
      await submitMessage(page, "Keep running until the queued turn is ready.");
      await gate.waitForHeldServerMessage("agent.message.send.response");
      await expectRunningAgentChrome(page, title);
      await queueMessage(page, secondPrompt);
      await expect(page.getByRole("button", { name: "Send queued message now" })).toBeVisible();

      await expectComposerDraft(page, "");
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(1);
      gate.releaseHeldServerMessage("agent.message.send.response");
      gate.holdNextServerMessage("agent.cancel.response");
      await page.getByRole("button", { name: "Stop agent", exact: true }).click();
      await gate.waitForHeldServerMessage();
      await expect(page.getByRole("button", { name: "Resume queue" })).toBeVisible();
      await expect(page.getByTestId("user-message").filter({ hasText: secondPrompt })).toHaveCount(
        0,
      );
      await page.getByRole("button", { name: "Resume queue" }).click();

      await expect(page.getByTestId("user-message").filter({ hasText: secondPrompt })).toHaveCount(
        1,
      );
      await expectRunningAgentChrome(page, title);
      await expectAgentReadyToInterrupt(page);

      gate.holdNextConnectionRequest("agent.cancel.request");
      await page.getByRole("button", { name: "Stop agent", exact: true }).click();
      await gate.waitForHeldConnectionRequest();
      await expect(
        page.getByRole("button", { name: "Canceling agent", exact: true }),
      ).toBeVisible();

      gate.releaseHeldServerMessage();
      await expect(
        page.getByRole("button", { name: "Canceling agent", exact: true }),
      ).toBeVisible();
      gate.releaseHeldConnectionRequest();
      await expectVisibleAgentSurfacesIdle(page);
      expect(gate.getConnectionRequests("agent.message.send.request")).toHaveLength(1);
      expect(gate.getConnectionRequests("agent.queue.reopen.request")).toHaveLength(1);
      expect(gate.getConnectionRequests("agent.cancel.request")).toHaveLength(2);
    } finally {
      await agent.cleanup();
    }
  });

  test("shows every agent surface idle after interrupting a submitted turn", async ({ page }) => {
    const title = "Interrupted submission";
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "submission-interrupt-",
      title,
      model: "one-minute-stream",
    });
    try {
      await openAgentRoute(page, agent);
      await expectComposerVisible(page);
      await submitMessage(page, "Interrupt this submitted turn.");
      await expectRunningAgentChrome(page, title);

      await cancelAgent(page);

      await expectAgentSurfacesIdle(page, title);
    } finally {
      await agent.cleanup();
    }
  });

  test("reconciles every agent surface when interrupt completion is missed", async ({ page }) => {
    const gate = await installDaemonWebSocketGate(page);
    const title = "Missed interrupt completion";
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "submission-missed-interrupt-",
      title,
      model: "one-minute-stream",
    });
    try {
      await openAgentRoute(page, agent);
      await expectComposerVisible(page);
      await submitMessage(page, "Interrupt without delivering the terminal event.");
      await expectRunningAgentChrome(page, title);
      gate.setAgentStreamEventSuppressed("turn_canceled", true);

      await cancelAgent(page);
      await gate.waitForAgentStreamEvent("turn_canceled");
      await agent.connection.agent.waitForFinish(agent.agentId, 30_000);

      await expectAgentSurfacesIdle(page, title);
    } finally {
      gate.setAgentStreamEventSuppressed("turn_canceled", false);
      await agent.cleanup();
    }
  });

  test("keeps layout stable when submitting to an agent with existing history", async ({
    page,
    submissionScenario,
  }) => {
    const prompt = "Hold this submission.";
    const composer = page.getByRole("textbox", { name: "Message agent..." }).first();
    await composer.fill(prompt);
    await expect(composer).toHaveValue(prompt);
    await expect(
      page.getByTestId("user-message").filter({ hasText: submissionScenario.existingPrompt }),
    ).toBeVisible();
    const finishTimelineRowStabilityCheck = await beginTimelineRowStabilityCheck(
      page,
      page.getByTestId("assistant-message").last(),
    );
    const assistantMessageCount = await page.getByTestId("assistant-message").count();
    const toolCallCount = await page.getByTestId("tool-call-badge").count();
    await composer.press("Enter");
    const userMessage = page.getByTestId("user-message").filter({ hasText: prompt }).last();
    await expect(userMessage).toBeVisible();
    await expect
      .poll(async () => page.getByTestId("assistant-message").count())
      .toBeGreaterThan(assistantMessageCount);
    await expect
      .poll(async () => page.getByTestId("tool-call-badge").count())
      .toBeGreaterThan(toolCallCount);
    await finishTimelineRowStabilityCheck();
  });

  test("keeps the submitted row stable through draft create handoff", async ({
    page,
    draftCreateScenario,
  }) => {
    test.setTimeout(120_000);
    const pending = await beginDraftCreateSubmission(page, draftCreateScenario);
    await completeDraftCreateSubmission(page, draftCreateScenario, pending);
  });

  for (const rejected of [false, true]) {
    for (const change of ["typed", "cleared", "pasted"] as const) {
      test(`keeps a ${change} follow-up draft when the previous message is ${rejected ? "rejected" : "accepted"}`, async ({
        page,
      }, testInfo) => {
        const gate = await installDaemonWebSocketGate(page);
        const agent = await seedMockAgentWorkspace({
          repoPrefix: "follow-up-",
          title: "Follow up",
          model: "ten-second-stream",
          featureValues: rejected ? { mockPromptRejections: 1 } : {},
        });
        try {
          await openAgentRoute(page, agent);
          await expectAgentIdle(page);
          gate.holdNextConnectionRequest("agent.message.send.request");
          if (change === "typed") {
            await attachImageFromMenu(page, IMAGE);
            await expectAttachmentPill(page, "composer-image-attachment-pill");
          }
          await submitMessage(page, "First prompt");
          await gate.waitForHeldConnectionRequest();
          await expectComposerDraft(page, "");
          if (change === "pasted") {
            await pasteFollowUpImage(page);
          } else {
            await fillComposerDraft(page, "Follow up B");
            if (change === "cleared") await fillComposerDraft(page, "");
          }
          const expectFollowUp = async () => {
            await expectComposerDraft(page, change === "typed" ? "Follow up B" : "");
            if (change === "pasted")
              await expectAttachmentPill(page, "composer-image-attachment-pill");
          };
          await expectFollowUp();
          gate.releaseHeldConnectionRequest();
          await gate.waitForServerMessage("agent.message.send.response");
          if (rejected)
            await expect(
              page.getByRole("alert").filter({ hasText: "Requested mock prompt rejection" }),
            ).toBeVisible();
          await page.screenshot({ path: testInfo.outputPath("settled.png") });
          await expectFollowUp();
          if (rejected) {
            const retry = page.getByRole("button", { name: "Retry", exact: true });
            await retry.click();
            await expect(
              page.getByRole("alert").filter({ hasText: "Requested mock prompt rejection" }),
            ).toHaveCount(0);
            await gate.waitForServerMessage("agent.message.send.response", 2);
            await expect(retry).toHaveCount(0);
            await expectFollowUp();
          }
          const sends = gate.getConnectionRequests("agent.message.send.request");
          expect(sends).toHaveLength(rejected ? 2 : 1);
          for (const send of sends) {
            expect(send).toMatchObject({ agentId: agent.agentId, text: "First prompt" });
            if (change === "typed")
              expect(send).toMatchObject({ images: [{ mimeType: "image/png" }] });
            else
              expect(send).not.toMatchObject({
                images: expect.arrayContaining([expect.anything()]),
              });
          }
          await page.reload();
          await expectComposerVisible(page);
          await expectFollowUp();
          await page.screenshot({ path: testInfo.outputPath("reloaded.png") });
        } finally {
          gate.restore();
          await agent.cleanup();
        }
      });
    }
  }

  test("can retry a rejected image message after sending the next draft", async ({
    page,
  }, testInfo) => {
    const gate = await installDaemonWebSocketGate(page);
    const agent = await seedMockAgentWorkspace({
      repoPrefix: "retry-image-",
      title: "Retry image",
      featureValues: { mockPromptRejections: 1 },
    });
    try {
      await openAgentRoute(page, agent);
      await expectAgentIdle(page);
      gate.holdNextConnectionRequest("agent.message.send.request");
      await attachImageFromMenu(page, IMAGE);
      await expectAttachmentPill(page, "composer-image-attachment-pill");
      await submitMessage(page, "First prompt");
      await gate.waitForHeldConnectionRequest();
      await fillComposerDraft(page, "Follow up B");
      gate.releaseHeldConnectionRequest();
      const retry = page.getByRole("button", { name: "Retry", exact: true });
      await expect(retry).toBeVisible();
      await submitMessage(page, "Follow up B");
      await gate.waitForServerMessage("agent.message.send.response", 2);
      await expectAgentIdle(page);
      await page.screenshot({ path: testInfo.outputPath("after-b.png") });

      await expect(retry).toBeEnabled();
      await page.reload();
      await expectComposerVisible(page);
      await expect(retry).toBeEnabled();
      await retry.click();
      await gate.waitForServerMessage("agent.message.send.response", 3);
      await expect(retry).toHaveCount(0);
      const sends = gate.getConnectionRequests("agent.message.send.request");
      expect(sends).toHaveLength(3);
      expect(sends[0]).toMatchObject({ text: "First prompt", images: [{ mimeType: "image/png" }] });
      expect(sends[1]).toMatchObject({ text: "Follow up B" });
      expect(sends[1]).not.toMatchObject({ images: expect.arrayContaining([expect.anything()]) });
      expect(sends[2]).toMatchObject({ text: "First prompt", images: [{ mimeType: "image/png" }] });
      expect(Reflect.get(sends[2], "images")).toEqual(Reflect.get(sends[0], "images"));
      await page.screenshot({ path: testInfo.outputPath("retried-a.png") });
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("restores a rejected submission and accepts its retry", async ({
    page,
    rejectionScenario,
  }) => {
    const prompt = "Restore this rejected submission.";
    await submitMessageThatWillBeRejected(page, prompt);
    await expectRejectedSubmissionRestored(page, { prompt, ...rejectionScenario });
    await retryRestoredSubmission(page, prompt);
  });

  test("restores an ambiguous Steer failure without retrying or interrupting", async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    const gate = await installDaemonWebSocketGate(page);
    const prompt = "Restore this ambiguous Steer submission.";
    const agent = await startRunningMockAgent(page, {
      prefix: `steer-ambiguous-${testInfo.workerIndex}-`,
      model: "one-minute-stream",
      prompt: "Keep this turn active while a Steer request fails. Fail the next steer request.",
    });
    try {
      await configureSteerInSettings(page);
      await page.goBack();
      await expectComposerVisible(page);
      await expectAgentReadyToInterrupt(page);
      const sendsBefore = gate.getConnectionRequestCount("agent.message.send.request");
      const cancelsBefore = gate.getConnectionRequestCount("agent.cancel.request");

      await submitMessageThatWillBeRejected(page, prompt);
      await expectRejectedSubmissionRestored(page, {
        prompt,
        errorMessage: "Requested mock steer transport failure",
        preservesActiveTurn: true,
      });

      expect(gate.getConnectionRequestCount("agent.message.send.request")).toBe(sendsBefore + 1);
      expect(gate.getConnectionRequestCount("agent.cancel.request")).toBe(cancelsBefore);
      expect(gate.getConnectionRequests("agent.message.send.request").at(-1)).toMatchObject({
        text: prompt,
        activeTurnBehavior: "steer",
      });
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("keeps an optimistic Steer prompt inside the active turn before acknowledgement", async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    const gate = await installDaemonWebSocketGate(page);
    const agent = await startRunningMockAgent(page, {
      prefix: `steer-optimistic-${testInfo.workerIndex}-`,
      model: "one-minute-stream",
      prompt: "Keep this turn active while the user steers it.",
    });
    try {
      await configureSteerInSettings(page);
      await page.goBack();
      await expectComposerVisible(page);
      await expectAgentReadyToInterrupt(page);
      gate.holdNextServerMessage("agent.message.send.response");
      await submitMessage(page, "hello");
      await gate.waitForHeldServerMessage("agent.message.send.response");
      await expect(page.getByText("hello", { exact: true })).toHaveCount(1);
      await expect(page.getByText(/^Worked for/)).toHaveCount(0);
      gate.releaseHeldServerMessage("agent.message.send.response");
      await expect(page.getByText("hello", { exact: true })).toHaveCount(1);
    } finally {
      gate.restore();
      await agent.cleanup();
    }
  });

  test("sends interrupt behavior on the wire when the user opts out of steering", async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    const gate = await gateNextAgentMessage(page);
    const agent = await startRunningMockAgent(page, {
      prefix: `interrupt-submission-${testInfo.workerIndex}-`,
      model: "one-minute-stream",
      prompt: "Keep this turn active until the user interrupts it.",
    });
    try {
      await configureInterruptInSettings(page);
      await page.goBack();
      await expectComposerVisible(page);
      await expectAgentReadyToInterrupt(page);

      const prompt = "Interrupt the running turn.";
      await fillComposerDraft(page, prompt);
      await expect(
        page.getByRole("button", { name: "Send and interrupt", exact: true }),
      ).toHaveCount(1);
      await composerLocator(page).press("Enter");

      const request = await gate.waitForRequest();
      expect(request.activeTurnBehavior).toBe("interrupt");
      gate.accept();
      await expect(page.getByTestId("user-message").filter({ hasText: prompt })).toHaveCount(1);
    } finally {
      await agent.cleanup();
    }
  });

  test("replays Claude-shaped steering inside one active turn", async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    await replaySteeredSleepTurnInBrowser(page, testInfo, "claude");
  });

  test("replays Codex-shaped steering inside one active turn", async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    await replaySteeredSleepTurnInBrowser(page, testInfo, "codex");
  });

  test("restores overlapping queued sends when their connection fails", async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000);
    const gate = await gateNextAgentMessage(page, "agent.queue.promote.request");
    const agent = await startRunningMockAgent(page, {
      prefix: `overlapping-queued-send-${testInfo.workerIndex}-`,
      model: "one-minute-stream",
      prompt: "Keep the agent running while messages queue.",
    });
    const prompts = ["Restore the first queued send.", "Restore the second queued send."];
    try {
      await queueMessage(page, prompts[0]);
      await queueMessage(page, prompts[1]);
      await page.getByRole("button", { name: "Send queued message now" }).first().click();
      await gate.waitForRequest(1);
      await page.getByRole("button", { name: "Send queued message now" }).nth(1).click();
      await gate.waitForRequest(2);
      await gate.disconnect();
      await page.reload();
      await expectComposerVisible(page);
      await expectQueuedSendFailuresRestored(page, prompts);
    } finally {
      await cancelAgent(page);
      await agent.cleanup();
    }
  });

  test("does not accept a failed submission from an unrelated running turn", async ({
    page,
    unrelatedRunningScenario,
  }) => {
    const prompt = "Restore this unsent prompt.";
    await submitMessageThatWillBeRejected(page, prompt);
    await unrelatedRunningScenario.gate.waitForRequest();
    await unrelatedRunningScenario.agent.connection.agent.sendAgentMessage(
      unrelatedRunningScenario.agent.agentId,
      "Start an unrelated turn.",
    );
    await expect(
      page.getByTestId("user-message").filter({ hasText: "Start an unrelated turn." }),
    ).toBeVisible();
    await unrelatedRunningScenario.gate.disconnect();
    await expectFailedSubmissionRestored(page, prompt);
  });

  test("keeps a submitted prompt before its response when canonical history arrives", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    await expectInterruptedTurnOrderAfterReconnect(page, testInfo);
  });

  test("keeps a streaming hidden submission before its output after workspace eviction", async ({
    page,
  }, testInfo) => {
    test.setTimeout(240_000);
    await expectHiddenStreamingSubmissionOrderAfterWorkspaceEviction(page, testInfo);
  });

  test("clears an attachment-only submission when canonical history arrives after a missed running transition", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    await expectCompletedSubmissionClearsAfterMissedRunningTransition(page, testInfo);
  });

  test("clears a provider acknowledgement that arrives before RPC acceptance", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    await expectProviderAcknowledgementBeforeRpcAcceptanceSettlesSubmission(page, testInfo);
  });

  test("keeps an old-daemon replacement answer after its interrupted prompt", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    await expectLegacyAssistantStartsAfterInterruptedPrompt(page, testInfo);
  });

  test("preserves newer live output when a stale canonical page arrives", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    await expectStaleCanonicalPagePreservesNewerLiveOutput(page, testInfo);
  });

  test("uses canonical order when another connection's turn overtakes a held submission", async ({
    page,
  }, testInfo) => {
    await expectCanonicalOrderWinsAcrossOverlappingConnections(page, testInfo);
  });

  test("keeps a daemon-handled submitted row after authoritative reload", async ({
    page,
  }, testInfo) => {
    await expectDaemonHandledSubmissionSurvivesReload(page, testInfo);
  });
});
