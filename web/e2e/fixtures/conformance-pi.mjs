// A local Pi wire peer, not an application/daemon response mock. Its non-semver
// version cannot trigger provider release lookups when installation UI is inspected.
import { appendFileSync } from "node:fs";
import readline from "node:readline";

if (process.argv.includes("--version")) {
  console.log("conformance-fixture");
  process.exit(0);
}
const model = {
  provider: "conformance",
  id: "reasoner",
  name: "Conformance Reasoner",
  reasoning: true,
  thinkingLevelMap: {
    off: "off",
    minimal: null,
    low: "low",
    medium: null,
    high: "high",
    xhigh: null,
    max: "max",
  },
};
const lines = readline.createInterface({ input: process.stdin });
for await (const line of lines) {
  const command = JSON.parse(line);
  appendFileSync(
    `${process.env.BYSPACE_HOME}/conformance-peer.jsonl`,
    JSON.stringify({ pid: process.pid, type: command.type }) + "\n",
  );
  let data = {};
  switch (command.type) {
    case "get_available_models":
      data = { models: [model] };
      break;
    case "get_state":
      data = {
        sessionId: "conformance-catalog",
        model,
        thinkingLevel: "high",
        isStreaming: false,
        isCompacting: false,
        messageCount: 0,
        pendingMessageCount: 0,
      };
      break;
    case "get_commands":
      data = { commands: [] };
      break;
    default:
      console.error(`Unexpected conformance peer operation: ${command.type}`);
      process.exit(2);
  }
  console.log(
    JSON.stringify({
      id: command.id,
      type: "response",
      command: command.type,
      success: true,
      data,
    }),
  );
}
