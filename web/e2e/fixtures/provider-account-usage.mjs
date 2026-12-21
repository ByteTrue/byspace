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

if (provider === "omp") {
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
