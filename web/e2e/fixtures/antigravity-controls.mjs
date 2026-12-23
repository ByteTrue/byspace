import { createInterface } from "node:readline";

if (process.argv.includes("--version")) {
  process.stdout.write("Antigravity CLI 1.5.25\n");
  process.exit(0);
}

// ACP selectors follow the pinned a657c855 Antigravity contract: grouped config choices
// override obsolete native model variants, and thinking belongs to the selected model.
const scenario = process.argv[2];
const openingModels = {
  "default-middle": "claude-opus-5-5",
  "default-last": "custom-high",
  "default-no-effort": "gemini-pro-orchestrator-neon",
};
let model = openingModels[scenario] ?? "gemini-4-neon";
let hasPrompt = false;
let mode = "default";
let permissionPromptId;
const modeLabels = {
  default: "Default",
  plan: "Plan",
  "accept-edits": "Accept edits",
  auto: "Auto",
};
const modes = Object.keys(modeLabels);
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
      id: "mode",
      category: "mode",
      type: "select",
      currentValue: mode,
      options: modes.map((value) => ({ value, name: modeLabels[value] })),
    },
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

function completePermissionPrompt(result) {
  const outcome = result?.outcome;
  const allowed = outcome?.outcome === "selected" && outcome.optionId === "allow";
  send({
    method: "session/update",
    params: {
      sessionId: "antigravity-controls",
      update: {
        sessionUpdate: "agent_message_chunk",
        content: {
          type: "text",
          text: `Permission ${allowed ? "allowed" : "denied"}; native mode ${mode}`,
        },
      },
    },
  });
  send({ id: permissionPromptId, result: { stopReason: "end_turn" } });
}

function setConfigOption(id, params) {
  const reject = (message) => send({ id, error: { code: -32602, message } });
  const failingChange = hasPrompt && params.value === "gemini-4-carbon";
  if (params.configId === "mode") {
    if (!modes.includes(params.value)) return reject("unknown mode");
    mode = params.value;
  } else if (params.configId === "engine") {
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
}

createInterface({ input: process.stdin }).on("line", (line) => {
  const { id, method, params, result } = JSON.parse(line);
  if (id === "approval" && !method) {
    completePermissionPrompt(result);
    return;
  }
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
          modes: {
            currentModeId: mode,
            availableModes: modes.map((modeId) => ({ id: modeId, name: modeLabels[modeId] })),
          },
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
    case "session/set_config_option":
      setConfigOption(id, params);
      break;
    case "session/prompt": {
      hasPrompt = true;
      if (params.prompt[0].text === "Request fixture approval") {
        permissionPromptId = id;
        send({
          id: "approval",
          method: "session/request_permission",
          params: {
            sessionId: "antigravity-controls",
            toolCall: { toolCallId: "fixture-action", title: "Harmless fixture action" },
            options: [
              { optionId: "allow", kind: "allow_once", name: "Allow" },
              { optionId: "deny", kind: "reject_once", name: "Deny" },
            ],
          },
        });
        break;
      }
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
