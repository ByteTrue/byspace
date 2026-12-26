import {
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  AgentStreamMessageSchema,
  AgentUpdateMessageSchema,
  normalizeSessionOutboundMessage,
  type AgentStreamMessage,
  type AgentUpdateMessage,
} from "@/protocol/messages";
import { expect, test, type Page } from "../support/fixtures";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";
import { waitForConfirm } from "../support/helpers/confirm-dialog";
import { checkedNodeFixtureCommand } from "../support/helpers/fixture-command";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";

const fixtureScript = fileURLToPath(new URL("../fixtures/provider-switch.mjs", import.meta.url));
// Validate the real executable and peer script before creating vendor state or saving commands.
checkedNodeFixtureCommand(process.execPath, fixtureScript);

const peers = mkdtempSync(path.join(tmpdir(), "byspace-provider-switch-handoff-"));
const targetGate = path.join(peers, "target.gate");
const targetLog = path.join(peers, "target.log");

function command(label: string): string[] {
  return checkedNodeFixtureCommand(
    process.execPath,
    fixtureScript,
    label,
    path.join(peers, `${label}.log`),
    path.join(peers, `${label}.json`),
    path.join(peers, `${label}.gate`),
  );
}

test.use({
  actionTimeout: 15_000,
  e2eDaemonConfig: {
    version: 1,
    daemon: {
      update: { autoCheck: false, autoDownload: false, idleAutoRestart: false },
      relay: { enabled: false },
      tunnel: { enabled: false },
    },
    agents: {
      providers: {
        ...Object.fromEntries(
          ["claude", "codex", "opencode", "pi"].map((id) => [id, { enabled: false }]),
        ),
        "switch-source": {
          extends: "acp",
          label: "Switch Source",
          command: command("source"),
        },
        "switch-target": {
          extends: "acp",
          label: "Switch Target",
          command: command("target"),
        },
      },
    },
  },
});

test.afterAll(() => {
  rmSync(peers, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
});

interface PeerPrompt {
  text: string;
  hasHistory: boolean;
  raw: string;
}

function targetPrompts(): PeerPrompt[] {
  let raw: string;
  try {
    raw = readFileSync(targetLog, "utf8");
  } catch {
    return [];
  }
  return raw
    .split("\n")
    .filter((line) => line.trim() !== "")
    .flatMap((line) => {
      const request = JSON.parse(line) as {
        method?: unknown;
        params?: { prompt?: unknown };
      };
      if (request.method !== "session/prompt" || !Array.isArray(request.params?.prompt)) {
        return [];
      }
      const blocks = request.params.prompt as Array<Record<string, unknown>>;
      const text = blocks
        .filter((block) => block.type === "text" && typeof block.text === "string")
        .map((block) => block.text as string)
        .join("\n");
      const hasHistory = blocks.some((block) => {
        if (block.type !== "resource") return false;
        const resource = block.resource as { uri?: unknown } | undefined;
        return resource?.uri === "byspace://chat-history";
      });
      return [{ text, hasHistory, raw: JSON.stringify(request) }];
    });
}

function findAgentRecordPath(agentId: string): string {
  const home = process.env.E2E_BYSPACE_HOME;
  if (!home) throw new Error("E2E_BYSPACE_HOME is not set");
  const stack = [path.join(home, "agents")];
  while (stack.length > 0) {
    const directory = stack.pop();
    if (!directory) continue;
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      const full = path.join(directory, entry.name);
      if (entry.isDirectory()) {
        stack.push(full);
      } else if (entry.isFile() && entry.name === `${agentId}.json`) {
        return full;
      }
    }
  }
  throw new Error(`Agent record ${agentId}.json not found under ${home}`);
}

interface AgentRecordFile {
  id?: string;
  provider?: string;
  persistence?: { sessionId?: string } | null;
  providerHistory?: {
    contextPending?: boolean;
    contextAttemptId?: string;
  } | null;
}

function readAgentRecord(recordPath: string): AgentRecordFile {
  return JSON.parse(readFileSync(recordPath, "utf8")) as AgentRecordFile;
}

function assertPersistedUncertain(recordPath: string, attemptId: string): void {
  const record = readAgentRecord(recordPath);
  expect(record.provider).toBe("switch-target");
  expect(record.providerHistory?.contextPending).toBe(true);
  expect(record.providerHistory?.contextAttemptId).toBe(attemptId);
  expect(record.persistence?.sessionId).toBeTruthy();
}

function readSessionMessagePayload(frame: string): unknown {
  let envelope: unknown;
  try {
    envelope = JSON.parse(frame);
  } catch {
    return null;
  }
  if (typeof envelope !== "object" || envelope === null || Array.isArray(envelope)) return null;
  if (!("type" in envelope) || envelope.type !== "session" || !("message" in envelope)) return null;
  return envelope.message;
}

function parseAgentStreamFrame(frame: string): AgentStreamMessage | null {
  const message = readSessionMessagePayload(frame);
  if (message === null) return null;
  const parsed = AgentStreamMessageSchema.safeParse(message);
  return parsed.success ? parsed.data : null;
}

function parseAgentUpdateFrame(frame: string): AgentUpdateMessage | null {
  const message = readSessionMessagePayload(frame);
  if (message === null) return null;
  const parsed = AgentUpdateMessageSchema.safeParse(message);
  if (!parsed.success) return null;
  const normalized = normalizeSessionOutboundMessage(parsed.data);
  return normalized.type === "agent_update" ? normalized : null;
}

interface HandoffRejectionEvidence {
  turnFailed: AgentStreamMessage | null;
  turnFailedFrame: string | null;
  recoveryUpdate: AgentUpdateMessage | null;
  recoveryUpdateFrame: string | null;
}

function readHandoffRejectionEvidence(
  frames: string[],
  agentId: string,
  attemptId: string,
  sessionId: string,
): HandoffRejectionEvidence {
  let turnFailed: AgentStreamMessage | null = null;
  let turnFailedFrame: string | null = null;
  let recoveryUpdate: AgentUpdateMessage | null = null;
  let recoveryUpdateFrame: string | null = null;
  for (const frame of frames) {
    if (turnFailed === null) {
      const stream = parseAgentStreamFrame(frame);
      if (!stream || stream.payload.agentId !== agentId) continue;
      const event = stream.payload.event;
      if (
        event.type === "turn_failed" &&
        event.provider === "switch-target" &&
        event.error.includes("controlled turn failure")
      ) {
        turnFailed = stream;
        turnFailedFrame = frame;
      }
      continue;
    }
    const update = parseAgentUpdateFrame(frame);
    if (!update || update.payload.kind !== "upsert" || update.payload.agent.id !== agentId) {
      continue;
    }
    const recovery = update.payload.agent.handoffRecovery;
    if (
      recovery?.attemptId === attemptId &&
      recovery.provider === "switch-target" &&
      recovery.sessionId === sessionId
    ) {
      recoveryUpdate = update;
      recoveryUpdateFrame = frame;
      break;
    }
  }
  return { turnFailed, turnFailedFrame, recoveryUpdate, recoveryUpdateFrame };
}

function boundedTail(file: string, limit = 64 * 1024): string {
  try {
    return readFileSync(file, "utf8").slice(-limit);
  } catch {
    return "";
  }
}

function boundedFrames(frames: string[], limit = 64 * 1024): string {
  return frames.slice(-120).join("\n").slice(-limit);
}

function daemonLogTail(home: string | undefined): string {
  return home ? boundedTail(path.join(home, "daemon.log")) : "";
}

function diagnosticRecordState(recordPath: string): unknown {
  try {
    return statSync(recordPath).isDirectory()
      ? "directory-replaces-record"
      : readAgentRecord(recordPath);
  } catch {
    return "unreadable";
  }
}

async function waitForHandoffRejectionEvidence(
  frames: string[],
  agentId: string,
  attemptId: string,
  sessionId: string,
  recordPath: string,
): Promise<string[]> {
  await expect
    .poll(
      () => {
        const evidence = readHandoffRejectionEvidence(frames, agentId, attemptId, sessionId);
        return evidence.turnFailed !== null && evidence.recoveryUpdate !== null;
      },
      { timeout: 30_000 },
    )
    .toBe(true);
  expect(statSync(recordPath).isDirectory()).toBe(true);
  const evidence = readHandoffRejectionEvidence(frames, agentId, attemptId, sessionId);
  if (
    !evidence.turnFailed ||
    !evidence.turnFailedFrame ||
    !evidence.recoveryUpdate ||
    !evidence.recoveryUpdateFrame
  ) {
    throw new Error("Released /reject did not produce the expected handoff rejection evidence");
  }
  const turnFailedEvent = evidence.turnFailed.payload.event;
  if (turnFailedEvent.type !== "turn_failed") {
    throw new Error("Expected a turn_failed stream frame for the rejected handoff attempt");
  }
  expect(evidence.turnFailed.payload.agentId).toBe(agentId);
  expect(turnFailedEvent.provider).toBe("switch-target");
  expect(turnFailedEvent.error).toContain("controlled turn failure");
  const recoveryUpdate = evidence.recoveryUpdate.payload;
  if (recoveryUpdate.kind !== "upsert") {
    throw new Error("Expected an upsert snapshot after the rejected handoff attempt");
  }
  expect(recoveryUpdate.agent.provider).toBe("switch-target");
  expect(recoveryUpdate.agent.handoffRecovery).toEqual({
    attemptId,
    provider: "switch-target",
    sessionId,
  });
  return [evidence.turnFailedFrame, evidence.recoveryUpdateFrame];
}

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

test("uncertain provider handoff requires explicit recovery without resending context", async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  rmSync(targetGate, { force: true });
  const agentFrames: string[] = [];
  page.on("websocket", (socket) => {
    socket.on("framereceived", ({ payload }) => {
      agentFrames.push(payload.toString());
    });
  });
  const workspace = await seedWorkspace({ repoPrefix: "provider-switch-handoff-" });
  let agentId: string | undefined;
  let ownedRecordPath: string | undefined;
  let ownedBackupPath: string | undefined;
  let handoffRejectionFrames: string[] = [];
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await choose(page, "switch-source", "base");
    await submitDraftAgent(page, "remember private source context");
    await expect(
      page.getByText("source: remember private source context; model base; thinking low", {
        exact: true,
      }),
    ).toBeVisible({ timeout: 30_000 });
    const before = await workspace.connection.agent.fetchAgents({ scope: "active" });
    const sourceAgent = before.entries.find(
      (entry) => entry.agent.provider === "switch-source",
    )?.agent;
    expect(sourceAgent).toBeTruthy();
    if (!sourceAgent) throw new Error("switch-source agent was not created");
    const sourceAgentId = sourceAgent.id;
    agentId = sourceAgentId;
    ownedRecordPath = findAgentRecordPath(sourceAgentId);
    const recordPath = ownedRecordPath;

    await choose(page, "switch-target", "base");
    await expect(page.getByTestId("provider-switch-draft")).toContainText("Next message switches");
    writeFileSync(targetGate, "hold-reject");
    agentFrames.length = 0;
    await send(page, "/reject");

    await expect
      .poll(() => targetPrompts().filter((prompt) => prompt.text === "/reject").length, {
        timeout: 30_000,
      })
      .toBe(1);
    const firstPrompt = targetPrompts()[0];
    expect(firstPrompt?.hasHistory).toBe(true);
    expect(firstPrompt?.raw).toContain("remember private source context");

    const backupPath = `${recordPath}.saved`;
    ownedBackupPath = backupPath;
    await expect
      .poll(() => {
        try {
          const record = readAgentRecord(recordPath);
          return (
            record.provider === "switch-target" &&
            record.providerHistory?.contextPending === true &&
            typeof record.providerHistory.contextAttemptId === "string" &&
            record.providerHistory.contextAttemptId.length > 0
          );
        } catch {
          return false;
        }
      })
      .toBe(true);
    const persistedUncertain = readFileSync(recordPath, "utf8");
    const originalRecord = JSON.parse(persistedUncertain) as AgentRecordFile;
    const attemptId = originalRecord.providerHistory?.contextAttemptId ?? "";
    const sessionId = originalRecord.persistence?.sessionId ?? "";
    expect(sessionId).not.toBe("");

    // Make the real Store's atomic outcome write fail after the peer receives
    // the prompt, leaving the pre-dispatch attempt record as the durable state.
    rmSync(backupPath, { force: true });
    renameSync(recordPath, backupPath);
    mkdirSync(recordPath);
    agentFrames.length = 0;
    writeFileSync(targetGate, "reject");
    handoffRejectionFrames = await waitForHandoffRejectionEvidence(
      agentFrames,
      sourceAgentId,
      attemptId,
      sessionId,
      recordPath,
    );
    rmSync(recordPath, { recursive: true, force: true });
    renameSync(backupPath, recordPath);
    expect(readFileSync(recordPath, "utf8")).toBe(persistedUncertain);
    assertPersistedUncertain(recordPath, attemptId);
    ownedBackupPath = undefined;

    await page.reload();
    const callout = page.getByTestId("agent-handoff-recovery");
    await expect(callout).toBeVisible({ timeout: 30_000 });
    await expect(callout.getByTestId("agent-handoff-recovery-identity")).toHaveText(
      `Provider switch-target · Session ${sessionId} · Attempt ${attemptId}`,
    );
    await expect(callout).toContainText("Provider handoff is uncertain");
    await expect(callout).toContainText(
      "Continuing will not resend that history, but native work may already have occurred.",
    );

    const promptCount = targetPrompts().length;
    const historyReceipts = targetPrompts().filter((prompt) => prompt.hasHistory).length;
    expect(promptCount).toBe(1);
    expect(historyReceipts).toBe(1);

    // Cancel leaves the durable mark and sends no native prompt.
    await callout.getByTestId("agent-handoff-recovery-action").click();
    const cancelled = await waitForConfirm(page);
    expect(targetPrompts()).toHaveLength(promptCount);
    expect(cancelled.message()).toContain("Continue without resending prior context?");
    expect(cancelled.message()).toContain("Native work may already have occurred");
    expect(cancelled.message()).toContain("will not resend the private chat history");
    await cancelled.dismiss();
    await expect(callout).toBeVisible();
    expect(targetPrompts()).toHaveLength(promptCount);
    assertPersistedUncertain(recordPath, attemptId);

    // A stale durable attempt is a real RPC failure and stays visible.
    const staleRecord = JSON.parse(persistedUncertain) as AgentRecordFile;
    staleRecord.providerHistory = {
      contextPending: staleRecord.providerHistory?.contextPending,
      contextAttemptId: `${attemptId}-stale`,
    };
    writeFileSync(recordPath, `${JSON.stringify(staleRecord, null, 2)}\n`);
    await callout.getByTestId("agent-handoff-recovery-action").click();
    const staleConfirm = await waitForConfirm(page);
    await staleConfirm.accept();
    const error = page.getByTestId("agent-handoff-recovery-error");
    await expect(error).toBeVisible();
    await expect(error).toContainText("Couldn't acknowledge the handoff.");
    await expect(error).toContainText("handoff changed");
    await expect(callout).toBeVisible();
    expect(targetPrompts()).toHaveLength(promptCount);
    writeFileSync(recordPath, persistedUncertain);
    assertPersistedUncertain(recordPath, attemptId);

    // Confirm clears only the marker; it does not send a prompt or resend context.
    await callout.getByTestId("agent-handoff-recovery-action").click();
    const confirmed = await waitForConfirm(page);
    expect(targetPrompts()).toHaveLength(promptCount);
    expect(confirmed.message()).toContain("Native work may already have occurred");
    await confirmed.accept();
    await expect(callout).toHaveCount(0, { timeout: 30_000 });
    await expect(page.getByTestId("agent-handoff-recovery-error")).toHaveCount(0);
    await expect
      .poll(() => {
        try {
          const record = readAgentRecord(recordPath);
          return (
            record.providerHistory?.contextPending === false &&
            !record.providerHistory.contextAttemptId
          );
        } catch {
          return false;
        }
      })
      .toBe(true);
    expect(targetPrompts()).toHaveLength(promptCount);

    await page.reload();
    await expect(page.getByTestId("agent-handoff-recovery")).toHaveCount(0);
    await expect(
      page.getByTestId("user-message").getByText("remember private source context", {
        exact: true,
      }),
    ).toBeVisible({ timeout: 30_000 });
    await expect(
      page.getByText("Switched from switch-source to switch-target", { exact: true }).first(),
    ).toBeVisible();
    await expect(page.getByTestId("agent-handoff-recovery")).toHaveCount(0);

    await send(page, "after recovery turn");
    await expect(
      page.getByText("target: after recovery turn; model base; thinking low", {
        exact: true,
      }),
    ).toBeVisible({ timeout: 30_000 });
    const promptsAfter = targetPrompts();
    expect(promptsAfter).toHaveLength(promptCount + 1);
    const recoveryPrompt = promptsAfter[promptsAfter.length - 1];
    expect(recoveryPrompt?.text).toBe("after recovery turn");
    expect(recoveryPrompt?.hasHistory).toBe(false);
    expect(recoveryPrompt?.raw).not.toContain("remember private source context");
    expect(promptsAfter.filter((prompt) => prompt.hasHistory)).toHaveLength(1);

    await page.reload();
    await expect(
      page.getByText("target: after recovery turn; model base; thinking low", {
        exact: true,
      }),
    ).toBeVisible();
    await expect(page.getByTestId("agent-handoff-recovery")).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("handoff-recovered.png") });
  } catch (failure) {
    const diagnostics: Record<string, unknown> = {
      agentId,
      recordPath: ownedRecordPath,
      targetPrompts: targetPrompts().length,
      agentFrames: boundedFrames(agentFrames),
      handoffRejectionFrames: boundedFrames(handoffRejectionFrames, 32 * 1024),
      daemonLog: daemonLogTail(process.env.E2E_BYSPACE_HOME),
    };
    if (ownedRecordPath) {
      diagnostics.record = diagnosticRecordState(ownedRecordPath);
    }
    try {
      await testInfo.attach("handoff-diagnostics.json", {
        body: JSON.stringify(
          {
            ...diagnostics,
            sourceLog: boundedTail(path.join(peers, "source.log")),
            targetLog: boundedTail(targetLog),
          },
          null,
          2,
        ),
        contentType: "application/json",
      });
    } catch {
      // Diagnostics are best-effort and must not replace the test failure.
    }
    await page
      .screenshot({ path: testInfo.outputPath("handoff-failure.png") })
      .catch(() => undefined);
    throw failure;
  } finally {
    if (ownedRecordPath && ownedBackupPath) {
      try {
        rmSync(ownedRecordPath, { recursive: true, force: true });
        renameSync(ownedBackupPath, ownedRecordPath);
      } catch {
        // Best-effort restore of the exact saved record before workspace cleanup.
      }
    }
    rmSync(targetGate, { force: true });
    await workspace.cleanup();
  }
});
