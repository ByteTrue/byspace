import { appendFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { createInterface } from "node:readline";

const args = process.argv.slice(2);
const alternateLaunch = args[0] === "--fixture-launch-b";
if (alternateLaunch) args.shift();
const root = process.env.BYSPACE_INSTALLATION_FIXTURE;
if (!root) throw new Error("Installation fixture needs its isolated state directory");
const versionFile = path.join(root, "version");
if (existsSync(root)) appendFileSync(path.join(root, "calls"), `${args.join(" ")}\n`);
function reportVersion() {
  if (existsSync(path.join(root, "inspect-fail"))) {
    process.stderr.write("Controlled inspection failed\n");
    process.exitCode = 3;
    return;
  }
  const defaultVersion = alternateLaunch ? "2.0.210" : "1.0.110";
  const version = existsSync(versionFile) ? readFileSync(versionFile, "utf8") : defaultVersion;
  process.stdout.write(`GitHub Copilot CLI ${version}.\n`);
}
if (args.at(-1) === "--version") {
  if (existsSync(root)) writeFileSync(path.join(root, "inspect-started"), "1");
  if (existsSync(path.join(root, "inspect-wait"))) {
    const timer = setInterval(() => {
      if (!existsSync(path.join(root, "inspect-release"))) return;
      clearInterval(timer);
      reportVersion();
    }, 50);
  } else {
    reportVersion();
  }
} else if (args.join(" ") === "update") {
  if (existsSync(path.join(root, "noisy-progress"))) {
    process.stdout.write(`DISCARDED_OUTPUT_START${"x".repeat(70 * 1024)}\u001b[31m\n`);
  }
  process.stdout.write("Controlled updater waiting\n");
  const timer = setInterval(() => {
    if (!existsSync(path.join(root, "release"))) return;
    clearInterval(timer);
    if (existsSync(path.join(root, "fail"))) {
      process.stderr.write("Controlled update failed\n");
      process.exitCode = 3;
    } else {
      writeFileSync(versionFile, "1.0.111");
      process.stdout.write("Controlled update succeeded\n");
    }
  }, 50);
} else if (args.length === 0 || (args.length === 1 && ["--acp", "acp"].includes(args[0]))) {
  createInterface({ input: process.stdin }).on("line", (line) => {
    const { id, method } = JSON.parse(line);
    let result = {};
    if (method === "initialize") result = { protocolVersion: 1, agentCapabilities: {} };
    if (method === "session/new") {
      result = {
        sessionId: "installation-fixture",
        modes: { currentModeId: "agent", availableModes: [{ id: "agent", name: "Agent" }] },
        models: {
          currentModelId: "controlled",
          availableModels: [{ modelId: "controlled", name: "Controlled model" }],
        },
      };
    }
    if (id !== undefined)
      process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", id, result })}\n`);
  });
} else {
  throw new Error(`Unexpected installation fixture arguments: ${args.join(" ")}`);
}
