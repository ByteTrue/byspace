import { appendFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import readline from "node:readline";

// Wire shapes: pinned a657c855, omp/rpc-types.ts and rpc-ui-permission-mapper.test.ts.
// This peer never executes tools or reads provider/user configuration.
const argv = process.argv.slice(2);
const modeIndex = argv.indexOf("--mode");
if (argv[modeIndex + 1] !== "rpc-ui")
  throw new Error(`OMP requires the catalog's rpc-ui launch: ${JSON.stringify(argv)}`);
const model = { provider: "fixture", id: "timeline", name: "OMP Timeline", input: ["text"] };
let recording = false;
let messageNumber = 0;
let currentText = "";
let currentID = "";
function send(event) {
  process.stdout.write(`${JSON.stringify(event)}\n`);
}
function reply(request, data = {}) {
  send({ type: "response", id: request.id, command: request.type, success: true, data });
}
function textStart(text) {
  currentID = `assistant-${++messageNumber}`;
  currentText = text;
  send({
    type: "message_start",
    message: { role: "assistant", responseId: currentID, content: [] },
  });
  send({
    type: "message_update",
    message: { role: "assistant", responseId: currentID },
    assistantMessageEvent: { type: "text_delta", delta: text },
  });
}
function finish() {
  const message = {
    role: "assistant",
    responseId: currentID,
    content: [{ type: "text", text: currentText }],
    stopReason: "stop",
  };
  send({ type: "message_end", message });
  send({ type: "turn_end", message });
  send({ type: "agent_end", messages: [message] });
}
function replySimpleRequest(request) {
  switch (request.type) {
    case "negotiate_protocol":
      reply(request, { protocolVersion: 2 });
      return true;
    case "get_state":
      reply(request, {
        model,
        sessionId: "omp-timeline",
        sessionFile: path.resolve("omp-session.jsonl"),
        isStreaming: false,
      });
      return true;
    case "get_available_models":
      reply(request, { models: [model] });
      return true;
    case "get_session_stats":
      reply(request, { tokens: { input: 0, output: 0 } });
      return true;
    case "get_messages":
    case "get_available_commands":
    case "get_subagents": {
      const field = {
        get_messages: "messages",
        get_available_commands: "commands",
        get_subagents: "subagents",
      }[request.type];
      reply(request, { [field]: [] });
      return true;
    }
    case "set_subagent_subscription":
      reply(request, { level: request.level });
      return true;
    case "set_host_tools":
      reply(request, { toolNames: (request.tools ?? []).map((tool) => tool.name) });
      return true;
    default:
      return false;
  }
}
send({ type: "ready", protocolVersion: 1 });
readline.createInterface({ input: process.stdin }).on("line", (line) => {
  const request = JSON.parse(line);
  if (request.type === "prompt") {
    recording = true;
    writeFileSync(path.resolve("omp-argv.json"), JSON.stringify(argv));
  }
  if (recording) appendFileSync(path.resolve("omp-peer.jsonl"), `${line}\n`);
  if (replySimpleRequest(request)) return;
  switch (request.type) {
    case "prompt":
      if (request.message === "fail") {
        send({
          type: "response",
          id: request.id,
          command: "prompt",
          success: false,
          error: "OMP fixture refused this turn",
        });
        break;
      }
      reply(request, { requestId: request.id, agentInvoked: true });
      send({ type: "agent_start" });
      send({ type: "turn_start" });
      if (request.message === "interrupt") {
        textStart("OMP waiting for interruption");
      } else if (request.message === "recover") {
        textStart("OMP recovered successfully");
        finish();
      } else {
        textStart("OMP streamed before question");
        send({
          type: "extension_ui_request",
          id: "omp-question",
          method: "select",
          title: "Which OMP route?",
          options: ["Safe route", "Fast route"],
        });
      }
      break;
    case "extension_ui_response":
      if (request.id !== "omp-question" || request.value !== "Safe route" || request.cancelled) {
        throw new Error(`Unexpected OMP answer: ${line}`);
      }
      send({
        type: "message_end",
        message: {
          role: "assistant",
          responseId: currentID,
          content: [{ type: "text", text: currentText }],
          stopReason: "toolUse",
        },
      });
      textStart("OMP peer received Safe route");
      finish();
      break;
    case "abort":
      reply(request);
      send({ type: "agent_end", messages: [], aborted: true });
      break;
    default:
      send({
        type: "response",
        id: request.id,
        command: request.type,
        success: false,
        error: `Unsupported fixture command: ${request.type}`,
      });
  }
});
