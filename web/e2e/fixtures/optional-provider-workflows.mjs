import { createInterface } from "node:readline";
import { appendFileSync, existsSync } from "node:fs";

// Synthetic native ACP only: no shell execution, installation, credentials or network access.
// Shapes follow pinned a657c855 FX file-tools, Hermes terminal-command/legacy-modes,
// Hoplite run-phase, and Mistral Vibe provider/tool-calls contracts.
const [provider, nativeLog] = process.argv.slice(2);
let policy = "ask";
let model = "devstral-2";
let thinking = "max";
let pendingPermission;
const levels = {
  "devstral-2": ["low", "high", "max"],
  "devstral-small": ["off", "high"],
  plain: [],
};

function send(frame) {
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...frame })}\n`);
}
function update(body) {
  send({ method: "session/update", params: { sessionId: "optional-browser", update: body } });
}
function message(text) {
  update({ sessionUpdate: "agent_message_chunk", content: { type: "text", text } });
}
function content(text) {
  return [{ type: "content", content: { type: "text", text } }];
}
function complete(id) {
  send({ id, result: { stopReason: "end_turn" } });
}
function reject(id, text) {
  send({ id, error: { code: -32602, message: text } });
}
function hermesOptions() {
  return [
    {
      id: "edit_approval_policy",
      category: "mode",
      type: "select",
      currentValue: policy,
      options: ["ask", "workspace_session", "session"].map((value) => ({ value, name: value })),
    },
  ];
}
function vibeOptions() {
  return [
    {
      id: "model",
      category: "model",
      type: "select",
      currentValue: model,
      options: [
        {
          value: "devstral-2",
          name: "Devstral 2",
          _meta: { thinking_levels: levels["devstral-2"] },
        },
        {
          value: "devstral-small",
          name: "Devstral Small",
          _meta: { thinking_levels: levels["devstral-small"] },
        },
        { value: "plain", name: "Plain", _meta: { thinking_levels: [] } },
      ],
    },
    {
      id: "thinking",
      category: "thought_level",
      type: "select",
      currentValue: thinking,
      options: ["off", "low", "high", "max"].map((value) => ({ value, name: value })),
    },
  ];
}
function modes(ids) {
  return { currentModeId: ids[0], availableModes: ids.map((id) => ({ id, name: id })) };
}
function openSession(request) {
  const catalog = {
    sessionId: "optional-browser",
    models: {
      currentModelId: "fixture-model",
      availableModels: [{ modelId: "fixture-model", name: "Fixture model" }],
    },
  };
  if (provider === "hermes") {
    catalog.modes = modes(["default", "accept_edits", "dont_ask"]);
    catalog.configOptions = hermesOptions();
  }
  if (provider === "mistral-vibe") {
    delete catalog.models;
    catalog.modes = modes(["ask", "accept-edits", "smart-approve", "auto-approve"]);
    catalog.configOptions = vibeOptions();
  }
  send({ id: request.id, result: catalog });
  if (provider === "mistral-vibe") {
    const timer = setInterval(() => {
      if (existsSync(`${nativeLog}.hold`) && !existsSync(`${nativeLog}.inventory`)) return;
      clearInterval(timer);
      update({
        sessionUpdate: "available_commands_update",
        availableCommands: [
          { name: "compact", description: "Compact native conversation" },
          { name: "custom-review", description: "Review using a native skill" },
        ],
      });
    }, 20);
  }
}
function setConfig(request) {
  const { configId, value } = request.params;
  if (provider === "hermes") {
    if (
      configId !== "edit_approval_policy" ||
      !["ask", "workspace_session", "session"].includes(value)
    )
      return reject(request.id, "Unknown native policy");
    policy = value;
    return send({ id: request.id, result: { configOptions: hermesOptions() } });
  }
  if (provider !== "mistral-vibe") return reject(request.id, "No config selector");
  if (configId === "model" && Object.hasOwn(levels, value)) {
    model = value;
    thinking = levels[model][0] ?? "off";
  } else if (configId === "thinking" && levels[model].includes(value)) thinking = value;
  else return reject(request.id, "Unsupported model or thinking level");
  send({ id: request.id, result: { configOptions: vibeOptions() } });
}
function ask(request, toolCall, options, finish) {
  pendingPermission = { id: request.id, finish };
  send({
    id: "native-permission",
    method: "session/request_permission",
    params: { sessionId: "optional-browser", toolCall, options },
  });
}
function hermesPrompt(request) {
  update({
    sessionUpdate: "tool_call",
    toolCallId: "terminal",
    title: "terminal: git status + 2 commands",
    kind: "execute",
    rawInput: null,
    content: content("$ git status && git diff && pwd"),
  });
  update({
    sessionUpdate: "tool_call_update",
    toolCallId: "terminal",
    status: "completed",
    rawInput: {},
    content: content("Synthetic terminal result"),
  });
  ask(
    request,
    { toolCallId: "read", title: "Read fixture.txt", kind: "read" },
    [
      { optionId: "yes", name: "Allow", kind: "allow_once" },
      { optionId: "no", name: "Deny", kind: "reject_once" },
    ],
    (choice) => message(`Hermes native policy ${policy}; permission ${choice}`),
  );
}
function hoplitePrompt(request) {
  const phase = (value, label) =>
    send({
      method: "_hoplite/run_phase",
      params: { sessionId: "optional-browser", runId: "fixture-run", phase: value, label },
    });
  phase("fetching_repository", "Cloning repository");
  let configured = false;
  const timer = setInterval(() => {
    if (!configured && existsSync(`${nativeLog}.configure`)) {
      configured = true;
      phase("configuring_workspace", "Configuring workspace");
    }
    if (configured && existsSync(`${nativeLog}.ready`)) {
      clearInterval(timer);
      phase(null, null);
      message("Synthetic Hoplite workspace ready");
      complete(request.id);
    }
  }, 20);
}
function fxPrompt(request) {
  update({
    sessionUpdate: "tool_call",
    toolCallId: "write",
    title: "Writing",
    kind: "edit",
    rawInput: { path: "hello.txt", content: "Written by the synthetic FX tool\n" },
  });
  update({ sessionUpdate: "tool_call_update", toolCallId: "write", status: "completed" });
  update({
    sessionUpdate: "tool_call",
    toolCallId: "edit",
    title: "Editing",
    kind: "edit",
    rawInput: { path: "a.ts", old_string: "old value", new_string: "intermediate value" },
  });
  update({
    sessionUpdate: "tool_call_update",
    toolCallId: "edit",
    status: "completed",
    rawInput: { path: "a.ts", old_string: "intermediate value", new_string: "final value" },
  });
  message("Synthetic FX completed");
  complete(request.id);
}
function vibePrompt(request) {
  const selection = `Vibe selected ${model}; thinking ${levels[model].length === 0 ? "none" : thinking}; mode ${policy}`;
  if (policy === "auto-approve") {
    message(selection);
    return complete(request.id);
  }
  update({
    sessionUpdate: "tool_call",
    toolCallId: "shell",
    title: "bash",
    kind: "execute",
    rawInput: { command: "printf lines" },
  });
  update({ sessionUpdate: "tool_call_update", toolCallId: "shell", content: content("line1\n") });
  update({ sessionUpdate: "tool_call_update", toolCallId: "shell", content: content("line2\n") });
  update({ sessionUpdate: "tool_call_update", toolCallId: "shell", title: "Running bash" });
  ask(
    request,
    { toolCallId: "shell" },
    [
      { optionId: "once", name: "Run once", kind: "allow_once" },
      { optionId: "always", name: "Always allow", kind: "allow_always" },
      { optionId: "deny", name: "Cancel", kind: "reject_once" },
    ],
    (choice) => {
      update({
        sessionUpdate: "tool_call_update",
        toolCallId: "shell",
        status: "completed",
        content: null,
        rawOutput: { stdout: "final stdout", stderr: "final stderr" },
      });
      message(`${selection}; permission ${choice}`);
    },
  );
}
const prompts = {
  fx: fxPrompt,
  hermes: hermesPrompt,
  hoplite: hoplitePrompt,
  "mistral-vibe": vibePrompt,
};
createInterface({ input: process.stdin }).on("line", (line) => {
  const request = JSON.parse(line);
  appendFileSync(nativeLog, `${JSON.stringify({ pid: process.pid, ...request })}\n`);
  if (request.id === "native-permission") {
    pendingPermission.finish(request.result.outcome.optionId);
    complete(pendingPermission.id);
    pendingPermission = undefined;
    return;
  }
  switch (request.method) {
    case "initialize":
      send({
        id: request.id,
        result: { protocolVersion: 1, agentCapabilities: { loadSession: true } },
      });
      break;
    case "session/new":
    case "session/load":
      openSession(request);
      break;
    case "session/set_config_option":
      setConfig(request);
      break;
    case "session/set_mode":
      if (
        provider !== "mistral-vibe" ||
        !["ask", "accept-edits", "smart-approve", "auto-approve"].includes(request.params.modeId)
      )
        return reject(request.id, "Unsupported mode");
      policy = request.params.modeId;
      send({ id: request.id, result: {} });
      break;
    case "session/cancel":
      if (pendingPermission) {
        send({ id: pendingPermission.id, result: { stopReason: "cancelled" } });
        pendingPermission = undefined;
      }
      if (request.id !== undefined) send({ id: request.id, result: {} });
      break;
    case "session/prompt":
      prompts[provider](request);
      break;
    default:
      if (request.id !== undefined) send({ id: request.id, result: {} });
  }
});
