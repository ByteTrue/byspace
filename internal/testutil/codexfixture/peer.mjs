// This peer never opens a network connection or reads provider/account state.
import fs from "node:fs";
import readline from "node:readline";

const [scenarioPath, marker, operation] = process.argv.slice(2);
if (marker !== "codex-identity-fixture" || !scenarioPath || !operation) process.exit(42);
const scenario = JSON.parse(fs.readFileSync(scenarioPath, "utf8"));
if (operation === "--version") {
  console.log("codex-cli 0.156.0");
  process.exit(0);
}
if (operation !== "app-server") process.exit(43);
for (const [key, expected] of Object.entries(scenario.expectedEnvironment ?? {})) {
  const actual = process.env[key];
  if (expected === null ? actual !== undefined : actual !== expected) {
    process.stderr.write("Controlled peer received an unexpected environment\n");
    process.exit(44);
  }
}

for await (const line of readline.createInterface({ input: process.stdin })) {
  const request = JSON.parse(line);
  fs.appendFileSync(scenario.capture, `${JSON.stringify(request)}\n`);
  let result;
  switch (request.method) {
    case "initialize":
      result = { userAgent: "codex-cli 0.156.0" };
      break;
    case "thread/start":
      result = { thread: { id: "started", modelProvider: request.params.modelProvider } };
      break;
    case "thread/resume":
      result = {
        thread: { id: request.params.threadId, modelProvider: scenario.savedProvider },
      };
      break;
    case "thread/read":
      result = {
        thread: {
          id: request.params.threadId,
          modelProvider:
            scenario.rows?.find((row) => row.id === request.params.threadId)?.modelProvider ??
            scenario.savedProvider,
          turns: [
            {
              id: "turn-1",
              items: [
                {
                  type: "userMessage",
                  id: "user-1",
                  content: [{ type: "inputText", text: "Fixture history" }],
                },
              ],
            },
          ],
        },
      };
      break;
    case "thread/fork":
      result = { thread: { id: "forked", modelProvider: request.params.modelProvider } };
      break;
    case "thread/list": {
      const providers = scenario.nativeProvider
        ? (request.params.modelProviders ?? [scenario.nativeProvider])
        : null;
      const requestCwd = typeof request.params.cwd === "string" ? request.params.cwd : "";
      const rows = [];
      for (const row of scenario.rows ?? []) {
        if (typeof row.cwd === "string" && row.cwd.trim() !== "") {
          rows.push(row);
          continue;
        }
        if (requestCwd.trim() === "") {
          rows.push(row);
          continue;
        }
        rows.push(Object.assign({}, row, { cwd: requestCwd }));
      }
      result = {
        data: providers ? rows.filter((row) => providers.includes(row.modelProvider)) : rows,
        nextCursor: null,
      };
      break;
    }
    case "collaborationMode/list":
      result = { data: [] };
      break;
    case "model/list":
      result = {
        data: [
          {
            id: "org/model",
            displayName: "Fixture model",
            isDefault: true,
            defaultReasoningEffort: "low",
            supportedReasoningEfforts: [{ reasoningEffort: "low", description: "Low" }],
            serviceTiers: [{ id: "priority", name: "Fast" }],
          },
        ],
      };
      break;
    case "turn/start":
      result = { turn: { id: "turn-1" } };
      break;
    default:
      console.log(
        JSON.stringify({
          jsonrpc: "2.0",
          id: request.id,
          error: { code: -32601, message: "Unexpected fixture RPC" },
        }),
      );
      continue;
  }
  if (result.thread && Object.hasOwn(scenario.resultProviders ?? {}, request.method)) {
    const providers = scenario.resultProviders[request.method];
    result.thread.modelProvider = Array.isArray(providers) ? providers.shift() : providers;
  }
  if (request.id !== undefined) {
    console.log(JSON.stringify({ jsonrpc: "2.0", id: request.id, result }));
  }
  if (request.method === "turn/start") {
    const threadId = request.params.threadId;
    console.log(
      JSON.stringify({
        jsonrpc: "2.0",
        method: "item/completed",
        params: {
          threadId,
          turnId: "turn-1",
          item: {
            type: "agentMessage",
            id: "reply-1",
            text: "Controlled Codex identity peer completed the turn.",
          },
        },
      }),
    );
    console.log(
      JSON.stringify({
        jsonrpc: "2.0",
        method: "turn/completed",
        params: { threadId, turn: { id: "turn-1", status: "completed" } },
      }),
    );
  }
}
