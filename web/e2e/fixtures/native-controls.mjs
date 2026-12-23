// Native wire peers derived from the pinned a657c855 provider contracts. No SDK or account access.
// Imported from #279 ca5472009; Codex tier cases extend that controlled native peer.
import { appendFileSync } from "node:fs";
import { createInterface } from "node:readline";

const provider = process.argv[2];
const args = process.argv.slice(3);
function flag(name, defaultValue) {
  const index = args.indexOf(name);
  return index === -1 ? defaultValue : args[index + 1];
}
function send(message) {
  process.stdout.write(`${JSON.stringify(message)}\n`);
}
if (args.includes("--version")) {
  const version = provider === "opencode" ? "2.5.1" : "0.156.0";
  process.stdout.write(provider === "claude" ? "2.1.284 (Claude Code)\n" : `${version}\n`);
  process.exit(0);
}
let model = flag("--model", provider === "claude" ? "sonnet" : "native-a");
let mode = flag("--permission-mode", "default");
let thinking = flag("--thinking", "medium");
const sessionId = flag("--resume", flag("--session", `native-${provider}-${process.pid}`));
let turn = 0;
const models = ["native-a", "native-b", "native-slow"].map((id) => ({
  id,
  provider: "owned",
  name: id,
  model: id,
  displayName: id,
  isDefault: id === "native-a",
  reasoning: true,
  input: ["text"],
  contextWindow: 200000,
  supportedReasoningEfforts: [
    { reasoningEffort: "low", description: "Low" },
    { reasoningEffort: "high", description: "High" },
  ],
  defaultReasoningEffort: "low",
  serviceTiers:
    id === "native-slow"
      ? []
      : [{ id: "priority", name: "Fast", description: "Faster processing" }],
}));
if (provider === "claude") {
  send({
    type: "system",
    subtype: "init",
    session_id: sessionId,
    slash_commands: ["compact"],
    models: ["sonnet", "opus", "haiku"].map((value) => ({ value })),
  });
}
for await (const line of createInterface({ input: process.stdin })) {
  const request = JSON.parse(line);
  if (provider === "claude") {
    if (request.type === "control_request") {
      const control = request.request;
      if (control.subtype === "set_permission_mode" && control.mode === "auto") {
        send({
          type: "control_response",
          response: {
            subtype: "error",
            request_id: request.request_id,
            error: "Auto mode is disabled by the controlled peer; select Plan or Always ask.",
          },
        });
        continue;
      }
      if (control.subtype === "set_model") model = control.model;
      if (control.subtype === "set_permission_mode") mode = control.mode;
      if (control.subtype === "apply_flag_settings") thinking = control.settings.effortLevel;
      send({
        type: "control_response",
        response: { subtype: "success", request_id: request.request_id, response: {} },
      });
    }
    if (request.type !== "user") continue;
    turn++;
    const text = `Native claude: model=${model}; mode=${mode}; turn=${turn}`;
    send({
      type: "assistant",
      session_id: sessionId,
      message: {
        id: `message-${turn}`,
        role: "assistant",
        content: [{ type: "text", text }],
        usage: { input_tokens: 10, output_tokens: 10 },
      },
    });
    send({
      type: "result",
      subtype: "success",
      session_id: sessionId,
      is_error: false,
      result: text,
      total_cost_usd: 0,
      num_turns: 1,
    });
  } else if (provider === "codex") {
    if (process.env.CODEX_CONTROL_CAPTURE) {
      appendFileSync(process.env.CODEX_CONTROL_CAPTURE, `${JSON.stringify(request)}\n`);
    }
    let result = {};
    if (request.method === "initialize")
      result = { userAgent: `codex-cli/${process.env.CODEX_CONTROL_VERSION || "0.156.0"}` };
    if (request.method === "model/list") result = { data: models, nextCursor: null };
    if (request.method === "collaborationMode/list")
      result = {
        data: [
          { name: "Code", mode: "default", model: "native-a" },
          { name: "Plan", mode: "plan", model: "native-a" },
        ],
      };
    if (request.method === "thread/start" || request.method === "thread/resume")
      result = { thread: { id: sessionId, turns: [] } };
    if (request.method === "turn/start") result = { turn: { id: `turn-${++turn}` } };
    if (request.id != null) send({ jsonrpc: "2.0", id: request.id, result });
    if (request.method !== "turn/start") continue;
    model = request.params.model;
    const turnId = `turn-${turn}`;
    function notify(method, params) {
      send({ jsonrpc: "2.0", method, params: { threadId: sessionId, turnId, ...params } });
    }
    notify("turn/started", { turn: { id: turnId, status: "inProgress" } });
    notify("item/completed", {
      item: {
        id: `message-${turn}`,
        type: "agentMessage",
        text: `Native codex: model=${model}; effort=${request.params.effort}; speed=${request.params.serviceTier}; plan=${request.params.collaborationMode?.mode}; turn=${turn}`,
      },
    });
    notify("turn/completed", { turn: { id: turnId, status: "completed" } });
  } else if (provider === "pi") {
    let data = {};
    if (request.type === "get_available_models") data = { models };
    if (request.type === "set_model") {
      model = request.modelId;
      data = { ...models.find((entry) => entry.id === model) };
    }
    if (request.type === "set_thinking_level") thinking = request.level;
    if (request.type === "get_state")
      data = {
        sessionId,
        model: { id: model.replace("owned/", ""), provider: "owned" },
        thinkingLevel: thinking,
        isStreaming: false,
        isCompacting: false,
        messageCount: turn * 2,
        pendingMessageCount: 0,
      };
    if (request.type === "get_commands") data = { commands: [] };
    send({ id: request.id, type: "response", command: request.type, success: true, data });
    if (request.type !== "prompt") continue;
    turn++;
    send({ type: "agent_start" });
    send({
      type: "message_end",
      message: {
        id: `message-${turn}`,
        role: "assistant",
        content: [
          {
            type: "text",
            text: `Native pi: model=${model.replace("owned/", "")}; thinking=${thinking}; turn=${turn}`,
          },
        ],
        stopReason: "stop",
        usage: { input: 10, output: 10, totalTokens: 20, cost: { total: 0 } },
      },
    });
    send({ type: "agent_end", willRetry: false });
    send({ type: "agent_settled" });
  } else {
    throw new Error(`Unknown native peer: ${provider}`);
  }
}
