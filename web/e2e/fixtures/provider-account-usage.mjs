import { readFileSync } from "node:fs";

const provider = process.argv[process.argv.indexOf("--provider") + 1];

function shouldFail() {
  const config = JSON.parse(readFileSync(`${process.env.BYSPACE_HOME}/config.json`, "utf8"));
  return config.agents?.providers?.[provider]?.failUsage === true;
}

const ompReport = {
  reports: [
    {
      provider: "openai-codex",
      limits: [
        {
          id: "five-hour",
          label: "5 hour",
          scope: { tier: "Fixture Plus" },
          window: { durationMs: 18000000, resetsAt: 1893456000000 },
          amount: { usedFraction: 0.37, remainingFraction: 0.63 },
        },
      ],
    },
  ],
};

if (process.argv.includes("--version")) {
  process.stdout.write(`${provider} fixture 1.0\n`);
  process.exit(0);
}

if (provider === "antigravity" && process.argv.includes("-p")) {
  if (!process.argv.includes("/usage") || !process.argv.includes("--output-format")) {
    process.exit(9);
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
  if (shouldFail()) {
    process.stderr.write("Fixture OMP usage refresh failed; check the configured helper.\n");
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
        const result =
          provider === "antigravity"
            ? {
                protocolVersion: 1,
                agentCapabilities: {},
                agentInfo: { name: "usage-fixture", version: "1.0" },
              }
            : {};
        process.stdout.write(`${JSON.stringify({ jsonrpc: "2.0", id: request.id, result })}\n`);
      } else if (request.method === "session/new") {
        process.stdout.write(
          `${JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { sessionId: "quota-fixture" } })}\n`,
        );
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
