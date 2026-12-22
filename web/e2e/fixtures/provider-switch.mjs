import { createInterface } from "node:readline";
import { appendFileSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { randomUUID } from "node:crypto";

// Deterministic native ACP peer. All state and gates are under the caller's
// isolated home; no accounts, network calls, tools or host-provider discovery.
const [label, log, stateFile, gate] = process.argv.slice(2);
let session = { id: randomUUID(), model: "base", thinking: "low" };
const pending = new Map();
const gateValue = () => (gate && existsSync(gate) ? readFileSync(gate, "utf8") : "");
const send = (message) =>
  process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", ...message })}\n`);
const configOptions = () => [
  {
    id: "engine",
    category: "model",
    type: "select",
    currentValue: session.model,
    options: [
      { value: "base", name: "Base" },
      { value: "alt", name: "Alternative" },
    ],
  },
  {
    id: "budget",
    category: "thought_level",
    type: "select",
    currentValue: session.thinking,
    options: [
      { value: "low", name: "Low" },
      { value: "high", name: "High" },
    ],
  },
];
const update = (text) =>
  send({
    method: "session/update",
    params: {
      sessionId: session.id,
      update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text } },
    },
  });
createInterface({ input: process.stdin }).on("line", (line) => {
  const req = JSON.parse(line);
  appendFileSync(log, `${JSON.stringify({ label, ...req })}\n`);
  const { id, method, params } = req;
  const result = (value) => send({ id, result: value });
  const reject = (message) => send({ id, error: { code: -32602, message } });
  if (method === "initialize")
    return result({
      protocolVersion: 1,
      agentCapabilities: {
        loadSession: true,
        promptCapabilities: {
          embeddedContext: gateValue() !== "no-context",
        },
      },
    });
  if (method === "session/new" || method === "session/load") {
    if (gateValue() === "fail") return reject("controlled startup failure");
    if (method === "session/load" && existsSync(stateFile))
      session = JSON.parse(readFileSync(stateFile, "utf8"));
    writeFileSync(stateFile, JSON.stringify(session));
    return result({
      sessionId: session.id,
      modes: { currentModeId: "agent", availableModes: [{ id: "agent", name: "Agent" }] },
      configOptions: configOptions(),
    });
  }
  if (method === "session/set_config_option") {
    if (params.configId === "engine") session.model = params.value;
    if (params.configId === "budget") session.thinking = params.value;
    writeFileSync(stateFile, JSON.stringify(session));
    return result({ configOptions: configOptions() });
  }
  if (method === "session/prompt") {
    const text = params.prompt
      .filter((block) => block.type === "text")
      .map((block) => block.text)
      .join("\n");
    if (text === "/tool") {
      send({
        method: "session/update",
        params: {
          sessionId: session.id,
          update: {
            sessionUpdate: "tool_call",
            toolCallId: "call-1",
            title: label + " tool",
            kind: "read",
            status: "completed",
            content: [],
          },
        },
      });
    }
    if (text === "/reject") {
      if (gateValue() === "hold-reject") {
        pending.set(id, text);
        const timer = setInterval(() => {
          if (!pending.has(id)) {
            clearInterval(timer);
            return;
          }
          if (gateValue() === "hold-reject") return;
          clearInterval(timer);
          if (!pending.delete(id)) return;
          reject("controlled turn failure");
        }, 10);
        return;
      }
      return reject("controlled turn failure");
    }
    for (const block of params.prompt.filter((candidate) => candidate.type === "resource")) {
      send({
        method: "session/update",
        params: {
          sessionId: session.id,
          update: { sessionUpdate: "user_message_chunk", content: block },
        },
      });
    }
    if (text === "/hold") {
      pending.set(id, text);
      update(`${label} waiting`);
      return;
    }
    update(`${label}: ${text}; model ${session.model}; thinking ${session.thinking}`);
    return result({ stopReason: "end_turn" });
  }
  if (method === "session/cancel") {
    for (const [requestId] of pending) send({ id: requestId, result: { stopReason: "cancelled" } });
    pending.clear();
    return;
  }
  if (id !== undefined) result({});
});
