// ACP wire fixture for the pinned Antigravity selector contract (a657c855).
// Native models deliberately disagree with the grouped, canonical config selector.
const { createInterface } = require("node:readline");
if (process.argv.includes("--version")) {
  console.log("Antigravity CLI 1.5.25");
  process.exit(0);
}
const failure = process.argv[2];
let model = "gemini-4-neon";
const thinking = {
  "gemini-4-neon": { currentValue: "high", values: ["low", "medium", "high", "xhigh"] },
  "gemini-4-carbon": { currentValue: "high", values: ["low", "medium", "high"] },
  "claude-opus-5-5": { currentValue: "medium", values: ["low", "medium", "high"] },
  custom: { currentValue: "low", values: ["low", "high"] },
  "custom-high": { currentValue: "medium", values: ["medium"] },
};
const choice = (value, name = value) => ({ value, name });
const selectorId = failure === "shared-category" ? "model" : "engine";
const configOptions = () => [
  ...(failure === "shared-category"
    ? [
        {
          id: "vendor",
          category: "model",
          type: "select",
          currentValue: "google",
          options: [choice("google")],
        },
      ]
    : []),
  {
    id: selectorId,
    category: "model",
    type: "select",
    currentValue: model,
    options: [
      {
        group: "Google",
        options: [
          choice("gemini-4-neon", "Gemini 4 Neon"),
          choice("gemini-4-carbon", "Gemini 4 Carbon"),
          choice("gemini-pro-orchestrator-neon", "Orchestrator (Neon)"),
        ],
      },
      {
        group: "Other",
        options: [
          choice("claude-opus-5-5", "Claude Opus 5.5"),
          choice("custom"),
          choice("custom-high", "Genuine suffix model"),
        ],
      },
    ],
  },
  ...(thinking[model]
    ? [
        {
          id: "budget",
          category: "thought_level",
          type: "select",
          currentValue: thinking[model].currentValue,
          options: thinking[model].values.map((value) => choice(value)),
        },
      ]
    : []),
];
const send = (message) => console.log(JSON.stringify({ jsonrpc: "2.0", ...message }));
function setConfigOption(id, params) {
  const reject = (message) => send({ id, error: { code: -32602, message } });
  if (params.configId === selectorId) {
    if (
      ![
        "gemini-4-neon",
        "gemini-4-carbon",
        "gemini-pro-orchestrator-neon",
        "claude-opus-5-5",
        "custom",
        "custom-high",
      ].includes(params.value)
    )
      return reject("unknown model");
    if (params.value === "gemini-4-carbon" && failure === "reject")
      return reject("model unavailable");
    if (params.value === "gemini-4-carbon" && failure === "unacknowledged")
      return send({ id, result: {} });
    if (params.value === "gemini-4-carbon" && failure === "unchanged")
      return send({ id, result: { configOptions: configOptions() } });
    model = params.value;
  } else if (params.configId === "budget") {
    if (!thinking[model]?.values.includes(params.value))
      return reject("unsupported thinking option");
    thinking[model].currentValue = params.value;
  } else return reject("unknown config option");
  send({ id, result: { configOptions: configOptions() } });
}

createInterface({ input: process.stdin }).on("line", (line) => {
  const { id, method, params } = JSON.parse(line);
  const reject = (message) => send({ id, error: { code: -32602, message } });
  switch (method) {
    case "initialize":
      send({ id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } });
      break;
    case "session/new":
    case "session/load":
      if (failure === "native-only") {
        model = "custom-high";
        send({
          id,
          result: {
            sessionId: "selector-session",
            models: {
              currentModelId: model,
              availableModels: [
                { modelId: "custom", name: "Custom" },
                { modelId: "custom-high", name: "Genuine suffix model" },
              ],
            },
          },
        });
        break;
      }
      send({
        id,
        result: {
          sessionId: "selector-session",
          models: {
            currentModelId: "gemini-4-neon-high",
            availableModels: [
              { modelId: "gemini-4-neon-high", name: "Obsolete Neon High" },
              { modelId: "gemini-4-carbon-low", name: "Obsolete Carbon Low" },
            ],
          },
          configOptions: configOptions(),
        },
      });
      break;
    case "session/set_model":
      if (failure !== "native-only") return reject("native selector is obsolete");
      if (!["custom", "custom-high"].includes(params.modelId))
        return reject("unknown native model");
      model = params.modelId;
      send({ id, result: {} });
      break;
    case "session/set_config_option":
      setConfigOption(id, params);
      break;
    case "session/prompt":
      send({
        method: "session/update",
        params: {
          sessionId: "selector-session",
          update: {
            sessionUpdate: "agent_message_chunk",
            content: { type: "text", text: "Selected " + model },
          },
        },
      });
      send({ id, result: { stopReason: "end_turn" } });
      break;
    default:
      send({ id, result: {} });
  }
});
