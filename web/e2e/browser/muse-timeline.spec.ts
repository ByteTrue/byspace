import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";
import { chooseQuestionOption, waitForQuestionPrompt } from "../support/helpers/questions";
import { choosePermissionAction, waitForPermissionPrompt } from "../support/helpers/permissions";

test.use({
  actionTimeout: 15_000,
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        muse: {
          enabled: true,
          command: [process.execPath, path.resolve("e2e/fixtures/muse-timeline.mjs")],
        },
      },
    },
  },
});

test("Muse MSP recovers questions and completion without duplicate deltas, accepts native responses and retries a failure", async ({
  page,
}, testInfo) => {
  test.setTimeout(150_000);
  const frames: string[] = [];
  page.on("websocket", (socket) => {
    socket.on("framesent", ({ payload }) => {
      const text = payload.toString();
      if (text.includes("permission")) frames.push(text);
    });
    socket.on("framereceived", ({ payload }) => {
      const text = payload.toString();
      if (
        text.includes("rpc_error") ||
        text.includes("permission") ||
        text.includes("timeline") ||
        text.includes("turn_failed")
      )
        frames.push(text);
    });
  });
  const workspace = await seedWorkspace({ repoPrefix: "muse-timeline-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
    await page.getByTestId("model-provider-muse").click();
    await page.getByTestId("model-row-muse-meta/timeline").click();
    await submitDraftAgent(page, "question");
    await expect(page.getByText("Muse streamed before question", { exact: true })).toBeVisible();
    await waitForQuestionPrompt(page);
    await page.screenshot({ path: testInfo.outputPath("muse-recovered-question.png") });
    await chooseQuestionOption(page, "Blue");
    await chooseQuestionOption(page, "Green");
    await page.getByTestId("question-form-primary-action").filter({ visible: true }).click();
    const failure = page.getByRole("alert").filter({ hasText: "Permission response failed" });
    await expect(failure).toBeVisible();
    await expect(failure).not.toContainText("Muse rejected this answer");
    await expect(page.getByTestId("question-form-card")).toBeVisible();
    await expect(page.getByRole("checkbox", { name: "Blue", exact: true })).toBeChecked();
    await expect(page.getByRole("checkbox", { name: "Green", exact: true })).toBeChecked();
    await page.screenshot({ path: testInfo.outputPath("muse-rejected-answer.png") });
    await page.getByRole("button", { name: "Retry", exact: true }).click();
    await expect(page.getByTestId("question-form-card")).toHaveCount(0);
    await expect(page.getByText("Muse peer received Blue", { exact: true })).toBeVisible();
    await waitForPermissionPrompt(page);
    await choosePermissionAction(page, "Allow once");
    await expect(
      page.getByRole("button", { name: "Approve final stage", exact: true }),
    ).toBeEnabled();
    await expect(page.getByText("Muse peer received Allow once", { exact: true })).toHaveCount(0);
    await expect(page.getByTestId("permission-request-question")).toHaveCount(1);
    await expect(page.getByTestId("permission-request-deny")).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("muse-second-stage.png") });
    await page.getByRole("button", { name: "Approve final stage", exact: true }).click();
    await expect(page.getByText("Muse peer received Allow once", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    const requests = (await readFile(path.join(workspace.repoPath, "muse-peer.jsonl"), "utf8"))
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line));
    const uuidV7 = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
    const answers = requests
      .filter((request) => request.method === "userInput/answer")
      .map((request) => request.params);
    expect(answers).toEqual(
      [0, 1].map(() => ({
        commandId: expect.stringMatching(uuidV7),
        sessionId: "muse-timeline",
        userInputId: "muse-question",
        answers: [{ questionId: "route", selectedLabels: ["Blue", "Green"] }],
      })),
    );
    expect(answers[0].commandId).not.toBe(answers[1].commandId);
    const decisions = requests
      .filter((request) => request.method === "approval/decide")
      .map((request) => request.params);
    expect(decisions).toEqual(
      [0, 0, 1].map((sourceIndex) => ({
        commandId: expect.stringMatching(uuidV7),
        sessionId: "muse-timeline",
        approvalId: "muse-approval",
        choiceId: "allow_once",
        requirementId: { approvalId: "muse-approval", sourceIndex },
      })),
    );
    expect(decisions[0]).toEqual(decisions[1]);
    expect(decisions[1].commandId).not.toBe(decisions[2].commandId);
    const messages = frames.map((frame) => JSON.parse(frame).message);
    const handles = messages
      .filter((message) => message?.type === "agent.permission.respond.request")
      .map((message) => message.requestId);
    expect(handles).toHaveLength(4);
    const [question, retry, , finalStage] = handles;
    expect(retry).toBe(question);
    expect(new Set(handles).size).toBe(3);
    for (const handle of handles) {
      expect(handle).toMatch(/\S/);
      expect(handle).not.toMatch(/muse-question|muse-approval/);
    }
    const resolutions = messages
      .filter((message) => message?.type === "agent_permission_resolved")
      .map((message) => message.payload.requestId);
    expect(resolutions).toEqual([question, finalStage]);
    expect(
      requests.filter((request) => request.method === "view/page").map((request) => request.params),
    ).toEqual([
      {
        sessionId: "muse-timeline",
        cursor: "v:muse-timeline:0",
        direction: "forward",
        limit: 1000,
      },
      {
        sessionId: "muse-timeline",
        cursor: "v:muse-timeline:2",
        direction: "forward",
        limit: 1000,
      },
      {
        sessionId: "muse-timeline",
        cursor: "v:muse-timeline:4",
        direction: "forward",
        limit: 1000,
      },
      {
        sessionId: "muse-timeline",
        cursor: "v:muse-timeline:11",
        direction: "forward",
        limit: 1000,
      },
    ]);
    await page.reload();
    await expect(page.getByText("Muse streamed before question", { exact: true })).toHaveCount(1);
    await expect(page.getByText("Muse peer received Blue", { exact: true })).toHaveCount(1);
    await expect(page.getByText("Muse peer received Allow once", { exact: true })).toHaveCount(1);
    await expect(page.getByTestId("question-form-card")).toHaveCount(0);
    const composer = page
      .getByRole("textbox", { name: "Message agent...", exact: true })
      .filter({ visible: true });
    await composer.fill("cancel");
    await composer.press("Enter");
    await waitForQuestionPrompt(page);
    await page.getByTestId("question-form-dismiss").click();
    await expect(page.getByText("Muse peer received cancellation", { exact: true })).toBeVisible();
    await expect(page.getByTestId("question-form-card")).toHaveCount(0);
    await composer.fill("interrupt");
    await composer.press("Enter");
    await expect(page.getByText("Muse waiting for interruption", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Stop agent", exact: true }).click();
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    await composer.fill("fail");
    await composer.press("Enter");
    await expect(page.getByText(/Muse fixture failed this turn/).first()).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("muse-failure.png") });
    await composer.fill("recover");
    await composer.press("Enter");
    await expect(page.getByText("Muse recovered successfully", { exact: true })).toBeVisible();
    const finalRequests = (await readFile(path.join(workspace.repoPath, "muse-peer.jsonl"), "utf8"))
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line));
    expect(finalRequests.filter((request) => request.method === "turn/interrupt")).toHaveLength(1);
    expect(
      finalRequests
        .filter((request) => request.method === "userInput/cancel")
        .map((request) => request.params),
    ).toEqual([
      {
        sessionId: "muse-timeline",
        commandId: expect.stringMatching(uuidV7),
        userInputId: "muse-cancel",
        reason: "Dismissed by user",
      },
    ]);
    await writeFile(testInfo.outputPath("muse-peer.json"), JSON.stringify(finalRequests, null, 2));
    await writeFile(
      testInfo.outputPath("muse-events.jsonl"),
      await readFile(path.join(workspace.repoPath, "muse-events.jsonl"), "utf8"),
    );
    await page.screenshot({ path: testInfo.outputPath("muse-recovered.png") });
  } catch (error) {
    await writeFile(testInfo.outputPath("browser-permission-frames.jsonl"), frames.join("\n"));
    await testInfo.attach("before-cleanup", {
      body: await page.locator("body").ariaSnapshot(),
      contentType: "text/plain",
    });
    await page.screenshot({ path: testInfo.outputPath("before-cleanup.png") });
    const peerRequests = await readFile(
      path.join(workspace.repoPath, "muse-peer.jsonl"),
      "utf8",
    ).catch(() => null);
    if (peerRequests !== null) {
      await writeFile(testInfo.outputPath("peer-requests.jsonl"), peerRequests);
    }
    const peerEvents = await readFile(
      path.join(workspace.repoPath, "muse-events.jsonl"),
      "utf8",
    ).catch(() => null);
    if (peerEvents !== null) {
      await writeFile(testInfo.outputPath("peer-events.jsonl"), peerEvents);
    }
    throw error;
  } finally {
    await workspace.cleanup();
  }
});
