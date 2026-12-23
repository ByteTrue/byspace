import { appendFileSync, readFileSync } from "node:fs";
import path from "node:path";

const provider = process.argv[process.argv.indexOf("--provider") + 1];
const isAntigravity = provider === "agy" || provider === "antigravity";

function shouldFail() {
  const config = JSON.parse(readFileSync(`${process.env.BYSPACE_HOME}/config.json`, "utf8"));
  return config.agents?.providers?.[provider]?.failUsage === true;
}

const ompReport = {
  reports: [
    {
      provider: "openai-codex",
      metadata: { accountId: "synthetic-omp-a", subscriptionPlan: "Fixture Plus" },
      limits: [
        {
          id: "five-hour",
          label: "5 hour",
          scope: { tier: "Fixture Plus" },
          window: { durationMs: 18000000, resetsAt: 1893456000000 },
          amount: { usedFraction: 0.37, remainingFraction: 0.63 },
        },
        { id: "requests", label: "Requests", amount: { used: 20, limit: 80, unit: "requests" } },
        { id: "credit", label: "Balance", amount: { remaining: 12.5, unit: "usd" } },
      ],
    },
  ],
};

if (process.argv.includes("--version")) {
  process.stdout.write(`${provider} fixture ${isAntigravity ? "1.5.15" : "1.0"}\n`);
  process.exit(0);
}

if (isAntigravity && process.argv.includes("-p")) {
  const usageArgs = process.argv.slice(process.argv.indexOf("-p"));
  if (JSON.stringify(usageArgs) !== JSON.stringify(["-p", "/usage", "--output-format", "json"])) {
    process.exit(9);
  }
  appendFileSync(path.join(process.env.BYSPACE_HOME, "usage-dispatch.jsonl"), `${provider}\n`);
  if (shouldFail()) {
    process.stdout.write(
      JSON.stringify({
        status: "ERROR",
        error: "private login token fixture-secret",
        response: "C:/private/account.json",
      }),
    );
    process.exit(1);
  }
  process.stdout.write(
    JSON.stringify({
      status: "SUCCESS",
      command: {
        name: "usage",
        data: {
          groups: [
            {
              name: "Claude models",
              buckets: [
                {
                  id: "weekly",
                  name: "Weekly Remaining",
                  window: "weekly",
                  remaining_fraction: 0.6,
                  reset_time: "2030-01-06T00:00:00Z",
                },
              ],
            },
          ],
        },
      },
    }),
  );
} else if (provider === "omp") {
  if (
    process.argv.includes("usage") &&
    JSON.stringify(process.argv.slice(4)) !== JSON.stringify(["usage", "--json"])
  ) {
    process.stderr.write("Unexpected OMP usage argv");
    process.exit(9);
  }
  if (shouldFail()) {
    process.stderr.write("private login token fixture-secret C:/private/account.json\n");
    process.exit(1);
  }
  process.stdout.write(JSON.stringify(ompReport));
} else {
  let buffer = "";
  process.stdin.setEncoding("utf8");
  process.stdin.on("data", (chunk) => {
    buffer += chunk;
    while (buffer.includes("\n")) {
      const newline = buffer.indexOf("\n");
      const line = buffer.slice(0, newline);
      buffer = buffer.slice(newline + 1);
      let request;
      try {
        request = JSON.parse(line);
      } catch {
        continue;
      }
      if (request.method === "initialize") {
        const result = isAntigravity
          ? {
              protocolVersion: 1,
              agentCapabilities: {},
              agentInfo: { name: "Antigravity ACP Server", version: "1.5.15" },
            }
          : {};
        process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", id: request.id, result })}\n`);
      } else if (request.method === "session/new") {
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { sessionId: "quota-fixture" } })}\n`,
        );
      } else if (request.method === "model/list") {
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { models: [] } })}\n`,
        );
      } else if (request.method === "session/start" || request.method === "session/resume") {
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { session: { sessionId: "quota-fixture" }, viewCursor: "quota-cursor", history: { items: [] } } })}\n`,
        );
      } else if (request.method === "session/list") {
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { sessions: [] } })}\n`,
        );
      } else if (request.method === "view/page") {
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { items: [], nextCursor: "quota-cursor", hasMore: false } })}\n`,
        );
      } else if (request.method === "turn/start") {
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { turnId: "quota-turn", commandId: request.params.commandId, disposition: "started" } })}\n`,
        );
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", method: "turn/completed", params: { sessionId: "quota-fixture", turnId: "quota-turn" } })}\n`,
        );
      } else if (request.method === "session/close" || request.method === "skill/list") {
        process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: {} })}\n`);
      } else if (request.method === "usage/read") {
        const response = shouldFail()
          ? {
              jsonrpc: "2.0",
              id: request.id,
              error: {
                code: -32001,
                message: "Fixture Muse usage refresh failed; sign in again and retry.",
              },
            }
          : {
              jsonrpc: "2.0",
              id: request.id,
              result: {
                usage: {
                  tier: "Fixture Muse Pro",
                  observedAtMs: 1893456000000,
                  window: {
                    usedPercent: 42,
                    resetsAtMs: 1893459600000,
                    windowDurationMins: 300,
                  },
                  weekly: { usedPercent: 61, resetsAtMs: 1893888000000 },
                },
              },
            };
        process.stdout.write(`${JSON.stringify(response)}\n`);
      }
    }
  });
}
