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
const requirementId = { approvalId: "muse-approval", sourceIndex: 0 };
function send(frame) {
  if (recording) appendFileSync(path.resolve("muse-events.jsonl"), `${JSON.stringify(frame)}\n`);
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...frame })}\n`);
}
function reply(request, result = {}) {
  send({ id: request.id, result });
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
          selection: { mode: "single", allowFreeText: true, minSelections: 1 },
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
      JSON.stringify([{ questionId: "route", selectedLabel: "Blue" }])
  )
    throw new Error(`Unexpected question answer: ${line}`);
  reply(request);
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
  reply(request);
  const settled = notify("approval/resolved", { approvalId: "muse-approval" });
  const answer = event("item/completed", {
    item: item("confirmed-approval", "Muse peer received Allow once"),
  });
  const ended = event("turn/completed", { terminal: "completed" });
  pages.set(settled.params.viewCursor, { events: [answer, ended], nextCursor: null });
  send({ method: "view/gap", params: { sessionId, after: settled.params.viewCursor } });
}
readline.createInterface({ input: process.stdin }).on("line", (line) => {
  const request = JSON.parse(line);
  const params = request.params ?? {};
  if (request.method === "session/start") recording = true;
  if (recording) appendFileSync(path.resolve("muse-peer.jsonl"), `${line}\n`);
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
    case "approval/decide":
      decideApproval(request, line);
      break;
    case "turn/interrupt":
      if (params.sessionId !== sessionId || params.turnId !== turnId)
        throw new Error(`Unexpected interrupt: ${line}`);
      reply(request, { commandId: params.commandId, turnId, status: "accepted" });
      notify("turn/completed", { terminal: "cancelled" });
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
