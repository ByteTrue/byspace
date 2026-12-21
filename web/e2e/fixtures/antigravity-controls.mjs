import { createInterface } from "node:readline";

// ACP selectors follow the pinned a657c855 Antigravity contract: grouped config choices
// override obsolete native model variants, and thinking belongs to the selected model.
const scenario = process.argv[2];
let model = "gemini-4-neon";
let hasPrompt = false;
const models = [
  ["gemini-4-neon", "Gemini 4 Neon"],
  ["gemini-4-carbon", "Gemini 4 Carbon"],
  ["gemini-pro-orchestrator-neon", "Orchestrator (Neon)"],
  ["claude-opus-5-5", "Claude Opus 5.5"],
  ["custom", "Custom"],
  ["custom-high", "Genuine suffix model"],
];
const budgets = {
  "gemini-4-neon": { currentValue: "high", values: ["low", "medium", "high", "xhigh"] },
  "gemini-4-carbon": { currentValue: "high", values: ["low", "medium", "high"] },
  "claude-opus-5-5": { currentValue: "medium", values: ["low", "medium", "high"] },
  custom: { currentValue: "low", values: ["low", "high"] },
  "custom-high": { currentValue: "medium", values: ["medium"] },
};

function configOptions() {
  const choice = ([value, name]) => ({ value, name });
  const options = [
    {
      id: "engine",
      category: "model",
      type: "select",
      currentValue: model,
      options: [
        { group: "Google", options: models.slice(0, 3).map(choice) },
        { group: "Other", options: models.slice(3).map(choice) },
      ],
    },
  ];
  const budget = budgets[model];
  if (budget) {
    options.push({
      id: "budget",
      category: "thought_level",
      type: "select",
      currentValue: budget.currentValue,
      options: budget.values.map((value) => ({ value, name: value })),
    });
  }
  return options;
}

function send(message) {
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...message })}\n`);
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
      send({
        id,
        result: {
          sessionId: "antigravity-controls",
          modes: { currentModeId: "agent", availableModes: [{ id: "agent", name: "Agent" }] },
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
      reject("native selector is obsolete");
      break;
    case "session/set_config_option": {
      const failingChange = hasPrompt && params.value === "gemini-4-carbon";
      if (params.configId === "engine") {
        if (!models.some(([value]) => value === params.value)) return reject("unknown model");
        if (failingChange && scenario === "reject") return reject("model unavailable");
        if (failingChange && scenario === "unacknowledged") return send({ id, result: {} });
        model = params.value;
      } else if (params.configId === "budget") {
        if (!budgets[model]?.values.includes(params.value))
          return reject("unsupported thinking option");
        budgets[model].currentValue = params.value;
      } else return reject("unknown config option");
      send({ id, result: { configOptions: configOptions() } });
      break;
    }
    case "session/prompt": {
      hasPrompt = true;
      const thinking = budgets[model]?.currentValue ?? "none";
      send({
        method: "session/update",
        params: {
          sessionId: "antigravity-controls",
          update: {
            sessionUpdate: "agent_message_chunk",
            content: { type: "text", text: `Selected ${model}; thinking ${thinking}` },
          },
        },
      });
      send({ id, result: { stopReason: "end_turn" } });
      break;
    }
    default:
      if (id !== undefined) send({ id, result: {} });
  }
});
