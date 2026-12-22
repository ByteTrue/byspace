import http from "node:http";
import readline from "node:readline";

if (process.argv[2] !== "configured-wrapper") process.exit(3);
const kind = process.env.BYSPACE_LIST_FIXTURE;
const cwd = process.env.BYSPACE_LIST_CWD;
if (process.argv.includes("--version")) {
  console.log("2.0.10");
  process.exit(0);
}
if (kind === "opencode") {
  if (!process.argv.includes("serve")) process.exit(4);
  const port = Number(process.argv[process.argv.indexOf("--port") + 1]);
  http
    .createServer((request, response) => {
      response.setHeader("Content-Type", "application/json");
      if (request.url.startsWith("/api/session")) {
        if (!request.url.includes(`directory=${encodeURIComponent(cwd)}`)) {
          response.writeHead(400).end("{}");
          return;
        }
        response.end(
          JSON.stringify({
            data: [
              {
                id: "configured-session",
                title: "Configured history",
                location: { directory: cwd },
                time: { updated: "2026-02-03T04:05:06Z" },
              },
            ],
            cursor: { next: null },
          }),
        );
      } else {
        response.end(JSON.stringify({ healthy: true, version: "2.0.10" }));
      }
    })
    .listen(port, "127.0.0.1");
} else {
  if (!process.argv.includes("app-server") || process.cwd() !== cwd) process.exit(5);
  for await (const line of readline.createInterface({ input: process.stdin })) {
    const request = JSON.parse(line);
    let result;
    if (request.method === "initialize") result = { userAgent: "session-fixture" };
    if (request.method === "thread/list") {
      if (request.params.cwd !== cwd) process.exit(6);
      result = {
        data: [
          {
            id: "configured-session",
            name: "Configured history",
            cwd,
            source: "cli",
            updatedAt: 1770091506,
          },
        ],
      };
    }
    if (result) console.log(JSON.stringify({ jsonrpc: "2.0", id: request.id, result }));
  }
}
