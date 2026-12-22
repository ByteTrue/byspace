// Deterministic native app-server fixture; publishes quota only on its own JSONL stream.
import { createInterface } from "node:readline";

if (process.argv.includes("--version")) {
  process.stdout.write("codex-cli 0.127.0\n");
  process.exit(0);
}

function send(message) {
  process.stdout.write(`${JSON.stringify(message)}\n`);
}
function notify(method, params) {
  send({ jsonrpc: "2.0", method, params });
}

const threadId = `fixture-${process.pid}`;
for await (const line of createInterface({ input: process.stdin })) {
  const request = JSON.parse(line);
  let result = {};
  if (request.method === "thread/start") result = { thread: { id: threadId } };
  if (request.method === "model/list") {
    result = {
      data: [
        {
          id: "fixture-codex",
          model: "fixture-codex",
          displayName: "Fixture Codex",
          isDefault: true,
        },
      ],
      nextCursor: null,
    };
  }
  if (request.method === "collaborationMode/list") result = { data: [] };
  const turnId = `quota-turn-${request.id}`;
  if (request.method === "turn/start") result = { turn: { id: turnId } };
  if (request.id != null) send({ jsonrpc: "2.0", id: request.id, result });
  if (request.method !== "turn/start") continue;
  notify("turn/started", { threadId, turn: { id: turnId, status: "inProgress" } });
  const prompt = (request.params.input ?? []).map((item) => item.text ?? "").join(" ");
  if (prompt.includes("change-account")) {
    notify("account/updated", { planType: "plus" });
  } else if (prompt.includes("unavailable")) {
    notify("account/rateLimits/updated", { rateLimits: null });
  } else {
    const second = prompt.includes("account-b");
    notify("account/rateLimits/updated", {
      rateLimits: {
        planType: second ? "Fixture Team" : "Fixture Plus",
        primary: { usedPercent: second ? 70 : 37, windowDurationMins: 300, resetsAt: 1893456000 },
        secondary: { usedPercent: second ? 80 : 61, windowDurationMins: 10080 },
        credits: { balance: second ? "4.25" : "12.50" },
      },
    });
    notify("account/rateLimits/updated", {
      rateLimits: {
        limitId: "code_review",
        limitName: "Code review",
        primary: { usedPercent: second ? 55 : 19, windowDurationMins: 10080 },
      },
    });
  }
  notify("thread/tokenUsage/updated", {
    threadId,
    tokenUsage: { last: { inputTokens: 500, totalTokens: 550 }, modelContextWindow: 200000 },
  });
  notify("turn/completed", { threadId, turn: { id: turnId, status: "completed" } });
}
