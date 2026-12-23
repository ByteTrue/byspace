import { createInterface } from "node:readline";
import { appendFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";

const [log, stateFile, gate] = process.argv.slice(2);
if (!log || !stateFile || !gate) throw new Error("controlled fixture paths required");
let thread = existsSync(stateFile)
  ? JSON.parse(readFileSync(stateFile, "utf8"))
  : { id: "controlled-native-thread", turns: [] };
const send = (msg) => process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...msg })}\n`);
const gateValue = () => (existsSync(gate) ? readFileSync(gate, "utf8") : "");
createInterface({ input: process.stdin }).on("line", (line) => {
  const req = JSON.parse(line);
  appendFileSync(log, `${line}\n`);
  const { id, method, params = {} } = req;
  const result = (value) => send({ id, result: value });
  const notify = (eventMethod, eventParams) =>
    send({ method: eventMethod, params: { threadId: thread.id, ...eventParams } });
  if (method === "thread/start" || method === "thread/resume") {
    writeFileSync(stateFile, JSON.stringify(thread));
    return result({ thread });
  }
  if (method === "thread/read") return result({ thread });
  if (method === "model/list")
    return result({
      data: [
        {
          id: "gpt-5.4",
          displayName: "Controlled Codex",
          isDefault: true,
          defaultReasoningEffort: "low",
          supportedReasoningEfforts: [{ reasoningEffort: "low", description: "Low" }],
          serviceTiers: [],
        },
      ],
      nextCursor: null,
    });
  if (method === "collaborationMode/list") return result({ data: [] });
  if (method === "turn/start") {
    function admit() {
      if (gateValue() === "wait-admission") {
        setTimeout(admit, 10);
        return;
      }
      if (gateValue() === "reject") {
        send({ id, error: { code: -32602, message: "controlled native admission rejection" } });
        return;
      }
      const turn = { id: `turn-${thread.turns.length + 1}`, status: "inProgress", items: [] };
      thread.turns.push(turn);
      notify("turn/started", { turn });
      result({ turn });
      if (gateValue() === "hold-after") {
        writeFileSync(stateFile, JSON.stringify(thread));
        return;
      }
      if (gateValue() === "fail-after") {
        turn.status = "failed";
        turn.error = { message: "controlled failure after native admission" };
        writeFileSync(stateFile, JSON.stringify(thread));
        notify("turn/completed", { turn });
        return;
      }
      turn.items.push({ type: "userMessage", id: `${turn.id}-user`, content: params.input });
      notify("item/completed", { turnId: turn.id, item: turn.items[0] });
      turn.items.push({
        type: "agentMessage",
        id: `${turn.id}-assistant`,
        text: "controlled native answer",
      });
      notify("item/completed", { turnId: turn.id, item: turn.items[1] });
      turn.status = "completed";
      writeFileSync(stateFile, JSON.stringify(thread));
      notify("turn/completed", { turn });
    }
    admit();
    return;
  }
  if (id !== undefined) result({});
});
