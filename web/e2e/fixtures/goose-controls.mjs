import { createInterface } from "node:readline";

// Goose's pinned native extensions enumerate configured backends and read defaults.
// Model values stay native in ACP; only BySpace's public catalog is qualified.
const scenario = process.argv[2];
let backend = "direct";
let model = "shared";
let hasPrompt = false;
const backends = [
  {
    providerId: "direct",
    providerName: "Direct",
    configured: true,
    models: [{ id: "shared", name: "Direct shared" }],
  },
  {
    providerId: "gateway",
    providerName: "Gateway",
    configured: true,
    models: [
      { id: "shared", name: "Gateway shared" },
      { id: "vendor/nested/model", name: "Nested model" },
    ],
  },
  {
    providerId: "unconfigured",
    providerName: "Unconfigured",
    configured: false,
    models: [{ id: "hidden", name: "Hidden" }],
  },
];

function configOptions() {
  return [
    {
      id: "provider",
      type: "select",
      currentValue: backend,
      options: backends
        .filter((entry) => entry.configured)
        .map((entry) => ({ value: entry.providerId, name: entry.providerName })),
    },
    {
      id: "model",
      category: "model",
      type: "select",
      currentValue: model,
      options: backends
        .find((entry) => entry.providerId === backend)
        .models.map((entry) => ({ value: entry.id, name: entry.name })),
    },
  ];
}

function send(message) {
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...message })}\n`);
}

function selectModel(id, params) {
  const failingChange = hasPrompt && params.value === "vendor/nested/model";
  if (failingChange && scenario === "reject") {
    return send({ id, error: { code: -32602, message: "native model rejected" } });
  }
  if (failingChange && scenario === "unacknowledged") return send({ id, result: {} });
  const availableModels = backends.find((entry) => entry.providerId === backend).models;
  if (!availableModels.some((entry) => entry.id === params.value)) {
    return send({ id, error: { code: -32602, message: "model unavailable on backend" } });
  }
  model = params.value;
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
      send({
        id,
        result: {
          sessionId: "goose-controls",
          modes: { currentModeId: "agent", availableModes: [{ id: "agent", name: "Agent" }] },
          configOptions: configOptions(),
        },
      });
      break;
    case "_goose/unstable/providers/list":
      send({ id, result: { entries: backends } });
      break;
    case "_goose/unstable/config/read":
      send({ id, result: { value: params.key === "GOOSE_PROVIDER" ? "direct" : "shared" } });
      break;
    case "session/set_config_option":
      if (params.configId === "provider") {
        if (!backends.some((entry) => entry.configured && entry.providerId === params.value))
          return reject("backend unavailable");
        backend = params.value;
        model = "shared";
      } else if (params.configId === "model") {
        return selectModel(id, params);
      } else return reject("unknown config option");
      send({ id, result: { configOptions: configOptions() } });
      break;
    case "session/set_model":
      reject("use native config options");
      break;
    case "session/prompt":
      hasPrompt = true;
      send({
        method: "session/update",
        params: {
          sessionId: "goose-controls",
          update: {
            sessionUpdate: "agent_message_chunk",
            content: { type: "text", text: `Selected ${backend}/${model}` },
          },
        },
      });
      send({ id, result: { stopReason: "end_turn" } });
      break;
    default:
      if (id !== undefined) send({ id, result: {} });
  }
});
