const { createInterface } = require("node:readline");
const fs = require("node:fs");
const [provider, capture, scenario = ""] = process.argv.slice(2);
const send = (frame) => process.stdout.write(JSON.stringify({ jsonrpc: "2.0", ...frame }) + "\n");
const update = (body) =>
  send({ method: "session/update", params: { sessionId: "fixture-session", update: body } });
const text = (value) => [{ type: "content", content: { type: "text", text: value } }];
const hermesPolicy = {
  id: "edit_approval_policy",
  category: "mode",
  type: "select",
  currentValue: "ask",
  options: ["ask", "workspace_session", "session"].map((value) => ({ value, name: value })),
};
const vibeOptions = [
  {
    id: "model",
    category: "model",
    type: "select",
    currentValue: "devstral-2",
    options: [
      {
        value: "devstral-2",
        name: "Devstral 2",
        _meta: { thinking_levels: ["low", "high", "max"] },
      },
      {
        value: "devstral-small",
        name: "Devstral Small",
        _meta: { thinking_levels: ["off", "high"] },
      },
      { value: "plain", name: "Plain", _meta: { thinking_levels: [] } },
    ],
  },
  {
    id: "thinking",
    category: "thought_level",
    type: "select",
    currentValue: "max",
    options: ["off", "low", "high", "max"].map((value) => ({ value, name: value })),
  },
];
const catalogs = {
  hermes: {
    modes: {
      currentModeId: "default",
      availableModes: ["default", "accept_edits", "dont_ask"].map((id) => ({ id, name: id })),
    },
    configOptions: [hermesPolicy],
  },
  "mistral-vibe": {
    configOptions: vibeOptions,
    modes: {
      currentModeId: "ask",
      availableModes: ["ask", "accept-edits", "smart-approve", "auto-approve"].map((id) => ({
        id,
        name: id,
      })),
    },
  },
};
let pendingPrompt;

function prompt(request) {
  if (provider === "hermes") {
    update({
      sessionUpdate: "tool_call",
      toolCallId: "terminal",
      title: "terminal: git status + 2 commands",
      kind: "execute",
      rawInput: null,
      content: text("$ git status && git diff && pwd"),
    });
    update({
      sessionUpdate: "tool_call_update",
      toolCallId: "terminal",
      status: "completed",
      rawInput: {},
      content: text("terminal result"),
    });
    if (scenario === "permission") {
      pendingPrompt = request.id;
      send({
        id: "permission",
        method: "session/request_permission",
        params: {
          sessionId: "fixture-session",
          toolCall: { toolCallId: "read", title: "Read", kind: "read" },
          options: [
            { optionId: "yes", name: "Allow", kind: "allow_once" },
            { optionId: "no", name: "Deny", kind: "reject_once" },
          ],
        },
      });
      return;
    }
  }
  if (provider === "mistral-vibe") {
    update({
      sessionUpdate: "tool_call",
      toolCallId: "shell",
      title: "bash",
      kind: "execute",
      rawInput: { command: "printf lines" },
    });
    update({
      sessionUpdate: "tool_call_update",
      toolCallId: "shell",
      content: text("line1\n"),
    });
    update({
      sessionUpdate: "tool_call_update",
      toolCallId: "shell",
      content: text("line2\n"),
    });
    update({ sessionUpdate: "tool_call_update", toolCallId: "shell", title: "Running bash" });
    if (scenario === "permission") {
      pendingPrompt = request.id;
      send({
        id: "permission",
        method: "session/request_permission",
        params: {
          sessionId: "fixture-session",
          toolCall: { toolCallId: "shell" },
          options: [
            { optionId: "once", name: "Run once", kind: "allow_once" },
            { optionId: "always", name: "Always allow", kind: "allow_always" },
            { optionId: "deny", name: "Cancel", kind: "reject_once" },
          ],
        },
      });
      return;
    }
    update({
      sessionUpdate: "tool_call_update",
      toolCallId: "shell",
      status: "completed",
      ...(scenario === "stream-only"
        ? {}
        : { content: null, rawOutput: { stdout: "final stdout", stderr: "final stderr" } }),
    });
  }
  if (provider === "hoplite") {
    const phase = (runId, value, label) =>
      send({
        method: "_hoplite/run_phase",
        params: { sessionId: "fixture-session", runId, phase: value, label },
      });
    phase("run-1", "fetching_repository", "Cloning repository");
    phase("run-1", "configuring_workspace", null);
    phase("run-1", null, null);
    phase("run-2", "fetching_repository", "Next run");
    send({
      method: "_hoplite/run_phase",
      params: { runId: "broken", phase: true, label: null },
    });
  }
  if (provider === "fx") {
    update({
      sessionUpdate: "tool_call",
      toolCallId: "write",
      title: scenario === "summaries" ? "Writing" : "write_file",
      kind: "edit",
      rawInput: { path: "hello.txt", content: "hi\n" },
    });
    update({ sessionUpdate: "tool_call_update", toolCallId: "write", status: "completed" });
    update({
      sessionUpdate: "tool_call",
      toolCallId: "edit",
      title: scenario === "summaries" ? "Editing" : "edit_file",
      kind: "edit",
      rawInput: { path: "a.ts", old_string: "a", new_string: "b" },
    });
    update({
      sessionUpdate: "tool_call_update",
      toolCallId: "edit",
      status: "completed",
      rawInput: { path: "a.ts", old_string: "b", new_string: "c" },
    });
  }
  send({ id: request.id, result: { stopReason: "end_turn" } });
}
createInterface({ input: process.stdin }).on("line", (line) => {
  const request = JSON.parse(line);
  fs.appendFileSync(capture, JSON.stringify(request) + "\n");
  if (request.id === "permission") {
    send({ id: pendingPrompt, result: { stopReason: "end_turn" } });
    return;
  }
  const reply = (result) => send({ id: request.id, result });
  switch (request.method) {
    case "initialize":
      reply({ protocolVersion: 1, agentCapabilities: { loadSession: true } });
      break;
    case "session/new":
    case "session/load":
      reply({ sessionId: "fixture-session", ...catalogs[provider] });
      if (provider === "mistral-vibe") {
        const commands = () =>
          update({
            sessionUpdate: "available_commands_update",
            availableCommands: [
              { name: "compact", description: "Compact" },
              { name: "custom-review", description: "Review" },
            ],
          });
        if (scenario === "gated-commands") {
          fs.writeFileSync(capture + ".opened", "");
          const timer = setInterval(() => {
            if (!fs.existsSync(capture + ".release")) return;
            clearInterval(timer);
            commands();
          }, 10);
        } else commands();
      }
      break;
    case "session/set_config_option":
      if (provider === "mistral-vibe") {
        const option = vibeOptions.find((entry) => entry.id === request.params.configId);
        option.currentValue = request.params.value;
        reply({ configOptions: vibeOptions });
        break;
      }
      hermesPolicy.currentValue = request.params.value;
      reply({ configOptions: [hermesPolicy] });
      break;
    case "session/prompt":
      prompt(request);
      break;
    case "session/close":
      reply({});
      break;
    default:
      reply({});
  }
});
