import { appendFileSync } from "node:fs";
import path from "node:path";
import readline from "node:readline";

// Pinned a657c855: muse-provider/test/fixtures/{text-reasoning,interrupt,staged-approval}.ndjson
// and server/{questions,recovery}.ts. Native MSP only; no service or tool execution.
const sessionId = "muse-timeline";
let turnId = "";
let recording = false;
let cursor = 0;
let pages = new Map([[`v:${sessionId}:0`, { events: [], nextCursor: null }]]);
let requirementId = { approvalId: "muse-approval", sourceIndex: 0 };
let rejectedAnswer = false;
let overloadedDecision = false;
const admitted = new Map();
const uuidV7 = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const commands = new Set([
  "session/start",
  "turn/start",
  "turn/interrupt",
  "userInput/answer",
  "userInput/cancel",
  "approval/decide",
  "session/close",
]);
function send(frame) {
  if (recording) appendFileSync(path.resolve("muse-events.jsonl"), `${JSON.stringify(frame)}\n`);
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...frame })}\n`);
}
function reply(request, result = {}) {
  const response = commands.has(request.method)
    ? { commandId: request.params.commandId, status: "accepted", ...result }
    : result;
  if (commands.has(request.method))
    admitted.set(request.params.commandId, {
      method: request.method,
      input: JSON.stringify(request.params),
      response,
    });
  send({ id: request.id, result: response });
}
function event(method, params = {}) {
  return {
    method,
    params: { sessionId, turnId, ...params, viewCursor: `v:${sessionId}:${++cursor}` },
  };
}
function notify(method, params) {
  const frame = event(method, params);
  send(frame);
  return frame;
}
function item(itemId, text, status = "completed") {
  return {
    itemId,
    kind: "agentMessage",
    turnId,
    recordedAt: "2026-05-01T12:00:00Z",
    revision: status === "completed" ? 2 : 1,
    status,
    text,
  };
}
function complete(text) {
  notify("item/completed", { item: item(`answer-${turnId}`, text) });
  notify("turn/completed", { terminal: "completed" });
}
function startTurn(request) {
  const params = request.params;
  turnId = params.commandId;
  reply(request, {
    commandId: params.commandId,
    turnId,
    disposition: "started",
    status: "accepted",
  });
  notify("turn/started", { commandId: params.commandId });
  const prompt = params.input.find((block) => block.type === "text").text;
  if (prompt === "interrupt") {
    notify("item/started", {
      item: item(`waiting-${turnId}`, "Muse waiting for interruption", "inProgress"),
    });
  } else if (prompt === "cancel") {
    notify("userInput/requested", {
      userInputId: "muse-cancel",
      toolName: "ask_user",
      questions: [
        {
          id: "cancel-route",
          header: "Cancel",
          question: "Decline this Muse question?",
          options: [{ label: "Continue" }],
          selection: { mode: "single", minSelections: 1 },
        },
      ],
    });
  } else if (prompt === "fail") {
    notify("turn/failed", { error: { message: "Muse fixture failed this turn" } });
  } else if (prompt === "recover") {
    complete("Muse recovered successfully");
  } else {
    const start = notify("item/started", { item: item("streamed", "", "inProgress") });
    const delta = notify("item/delta", {
      itemId: "streamed",
      field: "text",
      delta: "Muse streamed ",
    });
    const suffix = event("item/delta", {
      itemId: "streamed",
      field: "text",
      delta: "before question",
    });
    const question = event("userInput/requested", {
      userInputId: "muse-question",
      toolName: "ask_user",
      questions: [
        {
          id: "route",
          header: "Route",
          question: "Which Muse route?",
          options: [{ label: "Blue" }, { label: "Green" }],
          selection: { mode: "multiple", allowFreeText: false, minSelections: 1, maxSelections: 2 },
        },
      ],
    });
    pages = new Map([
      [start.params.viewCursor, { events: [delta, suffix], nextCursor: suffix.params.viewCursor }],
      [suffix.params.viewCursor, { events: [question], nextCursor: null }],
    ]);
    send({ method: "view/gap", params: { sessionId, after: start.params.viewCursor } });
  }
}
function answerQuestion(request, line) {
  const params = request.params;
  if (
    params.userInputId !== "muse-question" ||
    JSON.stringify(params.answers) !==
      JSON.stringify([{ questionId: "route", selectedLabels: ["Blue", "Green"] }])
  )
    throw new Error(`Unexpected question answer: ${line}`);
  if (!rejectedAnswer) {
    rejectedAnswer = true;
    send({
      id: request.id,
      error: {
        code: -32057,
        message: "Muse rejected this answer; please retry",
        data: { kind: "userInputAnswerInvalid" },
      },
    });
    return;
  }
  reply(request, { userInputId: params.userInputId });
  notify("userInput/settled", { userInputId: "muse-question" });
  notify("item/completed", { item: item("streamed", "Muse streamed before question") });
  notify("item/completed", { item: item("confirmed-question", "Muse peer received Blue") });
  notify("approval/requested", {
    approvalId: "muse-approval",
    currentRequirementId: requirementId,
    toolName: "bash",
    toolInput: { command: "echo fixture" },
    availableChoices: [
      { choiceId: "allow_once", label: "Allow once", decision: "approved", scope: "once" },
      { choiceId: "abort", label: "Reject", decision: "abort", scope: "once" },
    ],
  });
}
function decideApproval(request, line) {
  const params = request.params;
  if (
    params.approvalId !== "muse-approval" ||
    params.choiceId !== "allow_once" ||
    JSON.stringify(params.requirementId) !== JSON.stringify(requirementId)
  )
    throw new Error(`Unexpected approval: ${line}`);
  if (!overloadedDecision) {
    overloadedDecision = true;
    send({
      id: request.id,
      error: { code: -32001, message: "Intake overloaded", data: { kind: "overloaded" } },
    });
    return;
  }
  if (requirementId.sourceIndex === 0) {
    requirementId = { approvalId: "muse-approval", sourceIndex: 1 };
    // The next requirement reaches the reader before this stage's admission ACK.
    notify("approval/updated", {
      approvalId: "muse-approval",
      currentRequirementId: requirementId,
      toolName: "Second-stage approval",
      toolInput: { command: "echo second-stage" },
      availableChoices: [
        {
          choiceId: "allow_once",
          label: "Approve final stage",
          decision: "approved",
          scope: "once",
        },
      ],
    });
    reply(request, { approvalId: params.approvalId, terminal: false });
    return;
  }
  reply(request, { approvalId: params.approvalId, terminal: true });
  const settled = notify("approval/resolved", { approvalId: "muse-approval" });
  const answer = event("item/completed", {
    item: item("confirmed-approval", "Muse peer received Allow once"),
  });
  const ended = event("turn/completed", { terminal: "completed" });
  pages.set(settled.params.viewCursor, { events: [answer, ended], nextCursor: null });
  send({ method: "view/gap", params: { sessionId, after: settled.params.viewCursor } });
}
function cancelQuestion(request) {
  const params = request.params;
  if (params.userInputId !== "muse-cancel" || params.reason !== "Dismissed by user")
    throw new Error(`Unexpected cancel: ${JSON.stringify(request)}`);
  reply(request, { userInputId: params.userInputId });
  notify("userInput/settled", { userInputId: params.userInputId });
  complete("Muse peer received cancellation");
}

function interruptTurn(request) {
  const params = request.params;
  if (params.sessionId !== sessionId || params.turnId !== turnId)
    throw new Error(`Unexpected interrupt: ${JSON.stringify(request)}`);
  reply(request, { commandId: params.commandId, turnId, status: "accepted" });
  notify("turn/completed", { terminal: "cancelled" });
}

function replayCommand(request) {
  if (!commands.has(request.method)) return false;
  const params = request.params;
  if (!uuidV7.test(params.commandId))
    throw new Error(`${request.method} requires UUIDv7 commandId`);
  const prior = admitted.get(params.commandId);
  if (!prior) return false;
  if (prior.method !== request.method || prior.input !== JSON.stringify(params))
    throw new Error("Command replay changed input");
  send({ id: request.id, result: prior.response });
  return true;
}

readline.createInterface({ input: process.stdin }).on("line", (line) => {
  const request = JSON.parse(line);
  const params = request.params ?? {};
  if (request.method === "session/start") recording = true;
  if (recording) appendFileSync(path.resolve("muse-peer.jsonl"), `${line}\n`);
  if (replayCommand(request)) return;
  switch (request.method) {
    case "initialize":
      reply(request, {
        schema: { fingerprint: "fixture", version: 1 },
        serverInfo: { name: "muse", version: "1.4.1" },
      });
      break;
    case "initialized":
      break;
    case "model/list":
      reply(request, {
        models: [
          {
            modelId: "timeline",
            providerId: "meta",
            displayLabel: "Muse Timeline",
            isDefault: true,
          },
        ],
      });
      break;
    case "session/start":
      reply(request, {
        session: { sessionId, modelId: "timeline", providerId: "meta" },
        viewCursor: `v:${sessionId}:0`,
      });
      break;
    case "session/list":
      reply(request, { sessions: [] });
      break;
    case "skill/list":
      reply(request, { skills: [] });
      break;
    case "turn/start":
      startTurn(request);
      break;
    case "view/page": {
      const page = pages.get(params.cursor);
      if (!page) throw new Error(`Unexpected recovery cursor: ${line}`);
      reply(request, page);
      break;
    }
    case "userInput/answer":
      answerQuestion(request, line);
      break;
    case "userInput/cancel":
      cancelQuestion(request);
      break;
    case "approval/decide":
      decideApproval(request, line);
      break;
    case "turn/interrupt":
      interruptTurn(request);
      break;
    case "session/close":
      reply(request);
      break;
    default:
      send({
        id: request.id,
        error: { code: -32601, message: `Unsupported fixture method: ${request.method}` },
      });
  }
});
