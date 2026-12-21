import { createInterface } from "node:readline";

// Catalog-only fixtures: native OMP JSONL RPC and Muse MSP, not ACP facsimiles.
const [, , marker, provider, scenario, separator, ...presetArgs] = process.argv;
if (
  marker !== "--byspace-fixture" ||
  separator !== "--" ||
  scenario !== "success" ||
  !["omp", "muse"].includes(provider) ||
  presetArgs.some((arg) => !arg.trim())
) {
  throw new Error("Invalid native catalog fixture invocation");
}
const model = { provider: "fixture", id: "native", name: "Native fixture" };

function omp(request) {
  let data = {};
  switch (request.type) {
    case "get_available_models":
      data = { models: [model] };
      break;
    case "get_state":
      data = {
        sessionId: "omp-catalog",
        model,
        isStreaming: false,
        isCompacting: false,
        messageCount: 0,
        pendingMessageCount: 0,
      };
      break;
    case "get_messages":
      data = { messages: [] };
      break;
    case "get_subagents":
      data = { subagents: [] };
      break;
    case "get_available_commands":
      data = { commands: [] };
      break;
    case "set_subagent_subscription":
      break;
    default:
      process.stdout.write(
        `${JSON.stringify({ type: "response", id: request.id, command: request.type, success: false, error: "catalog-only fixture" })}\n`,
      );
      return;
  }
  process.stdout.write(
    `${JSON.stringify({ type: "response", id: request.id, command: request.type, success: true, data })}\n`,
  );
}

function muse(request) {
  let result;
  switch (request.method) {
    case "initialize":
      result = { schema: { fingerprint: "controlled-msp" } };
      break;
    case "model/list":
      result = {
        models: [
          {
            modelId: "native",
            providerId: "fixture",
            displayLabel: "Native fixture",
            isDefault: true,
            variants: [],
          },
        ],
      };
      break;
    case "initialized":
      return;
    default:
      process.stdout.write(
        `${JSON.stringify({ jsonrpc: "2.0", id: request.id, error: { code: -32601, message: "catalog-only fixture" } })}\n`,
      );
      return;
  }
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", id: request.id, result })}\n`);
}

if (provider === "omp") {
  const args = presetArgs;
  const modeIndex = args.indexOf("--mode");
  if (modeIndex === -1 || args[modeIndex + 1] !== "rpc-ui" || args.includes("rpc")) {
    throw new Error(`OMP must launch in rpc-ui mode, received ${JSON.stringify(args)}`);
  }
  process.stdout.write(`${JSON.stringify({ type: "ready" })}\n`);
}

createInterface({ input: process.stdin }).on("line", (line) => {
  const request = JSON.parse(line);
  if (provider === "omp") omp(request);
  else if (provider === "muse") muse(request);
  else throw new Error("Unknown native catalog fixture");
});
