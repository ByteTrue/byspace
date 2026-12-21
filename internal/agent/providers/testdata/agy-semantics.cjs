// Controlled Antigravity ACP contract fixture; never reads provider configuration.
const fs = require("node:fs");
const { createInterface } = require("node:readline");
const scenario = process.argv[2];
if (process.env.AGY_TEST_CAPTURE)
  fs.appendFileSync(process.env.AGY_TEST_CAPTURE, JSON.stringify(process.argv.slice(2)) + "\n");
if (process.argv.includes("--version")) {
  if (scenario === "version-empty") process.exit(0);
  if (scenario === "version-fail") process.exit(1);
  console.log("Antigravity CLI " + (scenario === "old" ? "1.5.0" : "1.5.25"));
  process.exit(0);
}
let mode = ["elevated-default", "unacknowledged-mode"].includes(scenario) ? "auto" : "default";
const modes = ["default", "plan", "accept-edits", "auto", "future"];
const options = () => [
  {
    id: "mode",
    category: "mode",
    type: "select",
    currentValue: mode,
    options: modes.map((value) => ({ value, name: value })),
  },
];
const send = (payload) => console.log(JSON.stringify({ jsonrpc: "2.0", ...payload }));
const update = (payload) =>
  send({ method: "session/update", params: { sessionId: "agy-fixture", update: payload } });
let pendingPromptId;
createInterface({ input: process.stdin }).on("line", (line) => {
  const { id, method, params } = JSON.parse(line);
  if (process.env.AGY_TEST_CAPTURE) fs.appendFileSync(process.env.AGY_TEST_CAPTURE, line + "\n");
  if (id === "approval" && !method) {
    send({ id: pendingPromptId, result: { stopReason: "end_turn" } });
    return;
  }
  switch (method) {
    case "initialize":
      send({
        id,
        result: {
          protocolVersion: 1,
          agentCapabilities: { loadSession: true },
          _meta: { antigravity: { systemPrompt: { append: scenario !== "no-append" } } },
        },
      });
      break;
    case "session/new":
    case "session/load":
      send({ id, result: { sessionId: "agy-fixture", configOptions: options() } });
      update({
        sessionUpdate: "available_commands_update",
        availableCommands: [{ name: "goal", description: "Set goal" }],
      });
      setTimeout(
        () =>
          update({
            sessionUpdate: "available_commands_update",
            availableCommands: [
              { name: "goal", description: "Set goal" },
              { name: "diagnose", description: "Skill", input: { hint: "<path>" } },
            ],
          }),
        80,
      );
      break;
    case "session/set_config_option":
      if (params.value === "future")
        return send({ id, error: { code: -32602, message: "native mode rejected" } });
      if (scenario === "unacknowledged-mode") {
        send({ id, result: { configOptions: options() } });
        break;
      }
      mode = params.value;
      send({ id, result: { configOptions: options() } });
      break;
    case "session/prompt":
      update({ sessionUpdate: "current_mode_update", currentModeId: mode });
      if (params.prompt[0].text === "approval") {
        pendingPromptId = id;
        send({
          id: "approval",
          method: "session/request_permission",
          params: {
            sessionId: "agy-fixture",
            toolCall: { toolCallId: "fixture-call", title: "Fixture action" },
            options: [
              { optionId: "allow", kind: "allow_once", name: "Allow" },
              { optionId: "deny", kind: "reject_once", name: "Deny" },
            ],
          },
        });
        break;
      }
      update({
        sessionUpdate: "agent_message_chunk",
        content: { type: "text", text: params.prompt[0].text },
      });
      send({ id, result: { stopReason: "end_turn" } });
      break;
    case "session/close":
      send({ id, result: {} });
      break;
  }
});
