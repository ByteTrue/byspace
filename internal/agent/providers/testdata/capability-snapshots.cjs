// Controlled ACP peer: no services, credentials, subprocesses or provider state.
const { createInterface } = require("node:readline");
const { appendFileSync } = require("node:fs");
const enabled = process.argv[2] !== "disabled";
const log = process.env.CAPABILITY_FIXTURE_LOG;
let model = "fixture-a";
let mode = "ask";
let thinking = "low";
const option = (id, category, currentValue, values) => ({
  id,
  category,
  name: category,
  type: "select",
  currentValue,
  options: values.map((value) => ({ value, name: value })),
});
const options = () =>
  enabled
    ? [
        option("model", "model", model, ["fixture-a", "fixture-b"]),
        option("mode", "mode", mode, ["ask", "edit"]),
        option("thought", "thought_level", thinking, ["low", "high"]),
      ]
    : [];
const send = (message) => console.log(JSON.stringify({ jsonrpc: "2.0", ...message }));
createInterface({ input: process.stdin }).on("line", (line) => {
  const request = JSON.parse(line);
  const { id, method, params } = request;
  if (log) appendFileSync(log, JSON.stringify(request) + "\n");
  if (id === undefined) return;
  switch (method) {
    case "initialize":
      send({
        id,
        result: {
          protocolVersion: 1,
          agentCapabilities: {
            loadSession: true,
            sessionCapabilities: { list: {} },
            promptCapabilities: { image: false },
          },
        },
      });
      break;
    case "session/new":
    case "session/load":
      send({ id, result: { sessionId: "capability-session", configOptions: options() } });
      break;
    case "session/set_config_option":
      if (!enabled) return send({ id, error: { code: -32602, message: "controls disabled" } });
      if (params.configId === "model") model = params.value;
      if (params.configId === "mode") mode = params.value;
      if (params.configId === "thought") thinking = params.value;
      send({ id, result: { configOptions: options() } });
      break;
    case "session/prompt":
      send({
        method: "session/update",
        params: {
          sessionId: "capability-session",
          update: {
            sessionUpdate: "agent_message_chunk",
            content: { type: "text", text: "Controlled reply " + model },
          },
        },
      });
      send({ id, result: { stopReason: "end_turn" } });
      break;
    default:
      send({ id, result: {} });
  }
});
