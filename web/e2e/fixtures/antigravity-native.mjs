import { appendFileSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { createInterface } from "node:readline";

if (process.argv.includes("--version")) {
  process.stdout.write("1.5.21\n");
  process.exit(0);
}

// The native payloads follow a657c855's provider.test.ts. This peer never executes tools.
const appDataIndex = process.argv.indexOf("--app-data-dir");
const base = process.argv[appDataIndex + 1];
if (appDataIndex < 0 || typeof base !== "string" || base.trim() === "" || !path.isAbsolute(base)) {
  throw new Error("A private absolute app-data directory is required");
}
const sessionId = "browser-native-parent";
let promptId;
let clientCapabilities;
let questionNumber = 0;
let promptText = "";

function send(message) {
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...message })}\n`);
}

function update(value) {
  send({ method: "session/update", params: { sessionId, update: value } });
}

function say(text) {
  update({ sessionUpdate: "agent_message_chunk", content: { type: "text", text } });
}

function receipt(value) {
  appendFileSync(path.join(base, "receipts.jsonl"), `${JSON.stringify(value)}\n`);
}

function finish(stopReason = "end_turn") {
  if (promptId === undefined) return;
  send({ id: promptId, result: { stopReason } });
  promptId = undefined;
}

function ask() {
  if (!clientCapabilities?.elicitation?.form)
    throw new Error("Form elicitation was not advertised");
  questionNumber += 1;
  const toolCallId = `ask-${questionNumber}`;
  update({
    sessionUpdate: "tool_call",
    toolCallId,
    name: "ask_question",
    title: "Run ask_question",
    kind: "other",
    status: "in_progress",
    rawInput: {
      questions: [{ question: "Pick a color:", options: ["Red", "Blue"], is_multi_select: false }],
    },
  });
  send({
    id: `elicit-${questionNumber}`,
    method: "elicitation/create",
    params: {
      sessionId,
      toolCallId,
      mode: "form",
      message: "The agent has a question.",
      requestedSchema: {
        type: "object",
        properties: {
          q1: {
            type: "string",
            title: "Pick a color:",
            oneOf: [
              { const: "1", title: "Red" },
              { const: "2", title: "Blue" },
            ],
          },
          q1_other: {
            type: "string",
            title: "Other",
            description: "Optional free-form answer to: Pick a color:",
          },
        },
      },
    },
  });
}

function transcript(id, steps) {
  const file = path.join(base, "brain", id, ".system_generated", "logs", "transcript.jsonl");
  mkdirSync(path.dirname(file), { recursive: true });
  writeFileSync(file, steps.map((step) => JSON.stringify(step)).join("\n") + "\n");
}

function delegate() {
  const child = "01234567-89ab-cdef-0123-456789abcdef";
  transcript(sessionId, [
    {
      type: "PLANNER_RESPONSE",
      status: "DONE",
      tool_calls: [
        {
          name: "invoke_subagent",
          args: { Role: '"Native Scout"', Prompt: '"Inspect synthetic input"' },
        },
      ],
    },
    {
      type: "GENERIC",
      status: "DONE",
      content: `Created the following subagent:\n{"conversationId":"${child}"}\n`,
    },
  ]);
  transcript(child, [
    {
      type: "PLANNER_RESPONSE",
      status: "DONE",
      content: "Native child is inspecting synthetic input.",
    },
    {
      type: "PLANNER_RESPONSE",
      status: "DONE",
      tool_calls: [{ name: "run_command", args: { CommandLine: '"synthetic-inspection"' } }],
    },
  ]);
  update({
    sessionUpdate: "tool_call",
    toolCallId: "invoke-native",
    name: "invoke_subagent",
    title: "Invoke subagent",
    kind: "other",
    status: "in_progress",
    rawInput: { Role: "Native Scout", Prompt: "Inspect synthetic input" },
  });
  update({
    sessionUpdate: "tool_call_update",
    toolCallId: "invoke-native",
    status: "completed",
    rawOutput: `Created the following subagent:\n{"conversationId":"${child}"}\n`,
  });
  // Native child tools can also be relayed over the parent's ACP stream. The child transcript
  // is authoritative, and the prefixed copies must never become parent timeline rows.
  update({
    sessionUpdate: "tool_call",
    toolCallId: `${child}:call_inspection`,
    name: "run_command",
    title: "Relayed synthetic-inspection",
    kind: "execute",
    status: "in_progress",
    rawInput: { CommandLine: "synthetic-inspection" },
  });
  update({
    sessionUpdate: "tool_call_update",
    toolCallId: `${child}:call_inspection`,
    status: "completed",
    rawOutput: { output: "Relayed duplicate output", exit_code: 0 },
  });
  say("Native delegation accepted.");
  finish();
}

createInterface({ input: process.stdin }).on("line", (line) => {
  const { id, method, params, result } = JSON.parse(line);
  if (method === "initialize") {
    clientCapabilities = params.clientCapabilities;
    send({ id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } });
  } else if (method === "session/new" || method === "session/load") {
    send({
      id,
      result: {
        sessionId,
        modes: {
          currentModeId: "default",
          availableModes: [{ id: "default", name: "Default" }],
        },
        models: {
          currentModelId: "native-fixture",
          availableModels: [{ modelId: "native-fixture", name: "Native fixture" }],
        },
      },
    });
  } else if (method === "session/prompt") {
    promptId = id;
    promptText = params.prompt.map((block) => block.text ?? "").join("");
    if (promptText === "Delegate to native worker") delegate();
    else if (promptText === "Fail the native executor") {
      say("\n⚠ agent executor error: synthetic executor failure\n");
      finish();
    } else if (promptText === "Quote an executor failure") {
      say("The documentation quotes `agent executor error: example`; this turn succeeded.");
      finish();
    } else {
      send({
        id: "approval",
        method: "session/request_permission",
        params: {
          sessionId,
          toolCall: {
            toolCallId: "approval-tool",
            name: "read_file",
            title: "Synthetic permission only",
            kind: "read",
            status: "pending",
            rawInput: { Path: "synthetic.txt" },
          },
          options: [
            { optionId: "allow_once", name: "Allow once", kind: "allow_once" },
            { optionId: "reject_once", name: "Reject", kind: "reject_once" },
          ],
        },
      });
    }
  } else if (id === "approval") {
    receipt({ kind: "approval", result });
    if (result.outcome.optionId !== "allow_once") throw new Error("Auto-approval was not enabled");
    say("Native permission accepted.\n");
    ask();
  } else if (typeof id === "string" && id.startsWith("elicit-")) {
    receipt({ kind: "question", result });
    if (promptId === undefined || promptText === "Ask and stop") return;
    update({
      sessionUpdate: "tool_call_update",
      toolCallId: `ask-${questionNumber}`,
      status: "completed",
      rawOutput: result,
    });
    say(`Native answer receipt: ${JSON.stringify(result)}`);
    finish(result.action === "accept" ? "end_turn" : "cancelled");
  } else if (method === "session/cancel") {
    receipt({ kind: "cancel" });
    update({
      sessionUpdate: "tool_call_update",
      toolCallId: `ask-${questionNumber}`,
      status: "completed",
    });
    say("Late canceled residue must stay hidden.");
    finish("cancelled");
  } else if (id !== undefined) {
    send({ id, result: {} });
  }
});
