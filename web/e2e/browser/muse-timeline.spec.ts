import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";
import {
  chooseQuestionOption,
  submitQuestionAnswers,
  waitForQuestionPrompt,
} from "../support/helpers/questions";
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
      if (text.includes("rpc_error") || text.includes("timeline") || text.includes("turn_failed"))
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
    await submitQuestionAnswers(page);
    await expect(page.getByText("Muse peer received Blue", { exact: true })).toBeVisible();
    await waitForPermissionPrompt(page);
    await choosePermissionAction(page, "Allow once");
    await expect(page.getByText("Muse peer received Allow once", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    const requests = (await readFile(path.join(workspace.repoPath, "muse-peer.jsonl"), "utf8"))
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line));
    expect(
      requests
        .filter((request) => request.method === "userInput/answer")
        .map((request) => request.params),
    ).toEqual([
      {
        sessionId: "muse-timeline",
        userInputId: "muse-question",
        answers: [{ questionId: "route", selectedLabel: "Blue" }],
      },
    ]);
    expect(
      requests
        .filter((request) => request.method === "approval/decide")
        .map((request) => request.params),
    ).toEqual([
      {
        sessionId: "muse-timeline",
        approvalId: "muse-approval",
        choiceId: "allow_once",
        requirementId: { approvalId: "muse-approval", sourceIndex: 0 },
      },
    ]);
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
        cursor: "v:muse-timeline:10",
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
    await writeFile(
      testInfo.outputPath("peer-requests.jsonl"),
      await readFile(path.join(workspace.repoPath, "muse-peer.jsonl"), "utf8"),
    );
    await writeFile(
      testInfo.outputPath("peer-events.jsonl"),
      await readFile(path.join(workspace.repoPath, "muse-events.jsonl"), "utf8"),
    );
    throw error;
  } finally {
    await workspace.cleanup();
  }
});
