import { existsSync, writeFileSync } from "node:fs";
import { createInterface } from "node:readline";

// Payload shapes follow pinned a657c855's dedicated ACP adapters. No provider CLI or auth.
const [, , marker, provider, scenario, separator, ...presetArgs] = process.argv;
if (
  marker !== "--byspace-fixture" ||
  separator !== "--" ||
  !["copilot", "cursor", "kimi", "kiro", "traecli"].includes(provider) ||
  !["success", "reject", "old-cli"].includes(scenario) ||
  presetArgs.some((arg) => !arg.trim())
) {
  throw new Error("Invalid dedicated ACP fixture invocation");
}
const sessionId = `${provider}-controlled-session`;
const agentMode = "https://agentclientprotocol.com/protocol/session-modes#agent";
const planMode = "https://agentclientprotocol.com/protocol/session-modes#plan";
let model = "standard";
let mode = provider === "copilot" ? agentMode : "agent";
let customAgent = "";
let fast = "off";
let allowAll = "off";
let thinking = "low";
let prompted = false;

function send(message) {
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...message })}\n`);
}

function select(id, category, currentValue, options) {
  return {
    id,
    type: "select",
    category,
    currentValue,
    options: options.map(([value, name]) => ({ value, name })),
  };
}

function configOptions() {
  const options = [
    select("model", "model", model, [
      ["standard", "Standard"],
      ["reasoner", "Reasoner"],
    ]),
  ];
  if (provider === "copilot") {
    options.push(
      select("mode", "mode", mode, [
        [agentMode, "Agent"],
        [planMode, "Plan"],
      ]),
      select("agent", "_agent", customAgent, [["reviewer", "Reviewer"]]),
      select("allow_all", "_allow_all", allowAll, [
        ["off", "Off"],
        ["on", "On"],
      ]),
    );
  }
  if (provider === "cursor") {
    options.push(
      select("fast", "fast", fast, [
        ["off", "Off"],
        ["on", "On"],
      ]),
    );
  }
  if (provider === "kimi" && model === "reasoner") {
    options.push(
      select("effort", "thought_level", thinking, [
        ["low", "Low"],
        ["high", "High"],
      ]),
    );
  }
  return options;
}

function commands() {
  if (provider === "kiro") {
    send({
      method: "_kiro.dev/commands/available",
      params: {
        sessionId,
        commands: [{ name: "/inspect", description: "Inspect controlled workspace" }],
        prompts: [
          {
            name: "review",
            description: "Controlled review skill",
            serverName: "skill:review",
            meta: { hint: "<path>" },
          },
        ],
      },
    });
  } else {
    send({
      method: "session/update",
      params: {
        sessionId,
        update: {
          sessionUpdate: "available_commands_update",
          availableCommands: [
            {
              name: "inspect",
              description: "Inspect controlled workspace",
              input: { hint: "<path>" },
            },
          ],
        },
      },
    });
  }
}

function stateReply() {
  return `Selected ${provider}/${model}; agent ${customAgent || "default"}; fast ${fast}; mode ${mode}; allow ${allowAll}; thinking ${provider === "kimi" && model === "reasoner" ? thinking : "none"}`;
}

function respondToPrompt(id) {
  const promptedMarker = process.env.BYSPACE_ACP_FIXTURE_PROMPTED;
  if (promptedMarker) writeFileSync(promptedMarker, "");
  const finishPrompt = () => {
    send({
      method: "session/update",
      params: {
        sessionId,
        update: {
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text: stateReply() },
        },
      },
    });
    send({ id, result: { stopReason: "end_turn" } });
  };
  const release = process.env.BYSPACE_ACP_FIXTURE_PROMPT_RELEASE;
  if (!release) {
    finishPrompt();
    return;
  }
  const waitForRelease = () => {
    if (existsSync(release)) finishPrompt();
    else setTimeout(waitForRelease, 10);
  };
  waitForRelease();
}

function handle({ id, method, params }) {
  const respond = (result) => send({ id, result });
  const reject = (message, code = -32602) => send({ id, error: { code, message } });
  switch (method) {
    case "initialize":
      respond({ protocolVersion: 1, agentCapabilities: { loadSession: true } });
      break;
    case "session/new":
    case "session/load":
      respond({
        sessionId,
        configOptions: configOptions(),
        modes: {
          currentModeId: mode,
          availableModes:
            provider === "copilot"
              ? [
                  { id: agentMode, name: "Agent" },
                  { id: planMode, name: "Plan" },
                ]
              : [{ id: "agent", name: "Agent" }],
        },
      });
      // Beyond generic ACP's 1.5s cap; dedicated Kiro/Trae/Cursor adapters must wait.
      setTimeout(commands, 1800);
      break;
    case "cursor/list_available_models":
      if (scenario === "old-cli") return reject("method not found", -32601);
      respond({
        models: [
          { value: "standard", name: "Standard", configOptions: [] },
          { value: "reasoner", name: "Reasoner", configOptions: [] },
        ],
      });
      break;
    case "session/set_config_option":
      if (params.configId === "model") model = params.value;
      else if (params.configId === "agent") customAgent = params.value;
      else if (params.configId === "mode") mode = params.value;
      else if (params.configId === "allow_all") allowAll = params.value;
      else if (params.configId === "effort") thinking = params.value;
      else if (params.configId === "fast") {
        if (prompted && scenario === "reject") return reject("Fast is temporarily unavailable");
        fast = params.value;
      } else return reject("unknown config option");
      respond({ configOptions: configOptions() });
      break;
    case "session/set_model":
      model = params.modelId;
      respond({});
      break;
    case "session/set_mode":
      mode = params.modeId;
      respond({});
      break;
    case "session/prompt":
      prompted = true;
      respondToPrompt(id);
      break;
    default:
      if (id !== undefined) respond({});
  }
}

createInterface({ input: process.stdin }).on("line", (line) => handle(JSON.parse(line)));
