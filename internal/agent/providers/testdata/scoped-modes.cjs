// Workspace-scoped ACP inventory; no external services or credentials.
const fs = require("node:fs");
const path = require("node:path");
const readline = require("node:readline");
let modes = [];
const send = (frame) => console.log(JSON.stringify({ jsonrpc: "2.0", ...frame }));
readline.createInterface({ input: process.stdin }).on("line", (line) => {
  const { id, method, params } = JSON.parse(line);
  switch (method) {
    case "initialize":
      send({ id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } });
      break;
    case "session/new":
    case "session/load": {
      const inventory = JSON.parse(fs.readFileSync(path.join(params.cwd, "modes.json"), "utf8"));
      fs.appendFileSync(path.join(params.cwd, "launches.jsonl"), JSON.stringify({ method }) + "\n");
      if (inventory.error) {
        send({ id, error: { code: -32000, message: inventory.error } });
        break;
      }
      modes = inventory.modes;
      send({
        id,
        result: {
          sessionId: "scoped-modes-session",
          modes: { currentModeId: modes[0]?.id ?? "", availableModes: modes },
        },
      });
      break;
    }
    case "session/set_mode":
      if (!modes.some((mode) => mode.id === params.modeId)) {
        send({ id, error: { code: -32602, message: "native mode rejected" } });
      } else {
        send({ id, result: {} });
      }
      break;
    default:
      send({ id, result: {} });
  }
});
