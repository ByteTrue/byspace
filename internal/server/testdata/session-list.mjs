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
  if (
    JSON.stringify(process.argv.slice(3)) !==
    JSON.stringify(["serve", "--hostname", "127.0.0.1", "--port", "0"])
  )
    process.exit(4);
  const password = process.env.OPENCODE_PASSWORD;
  if (!password || password.length < 32) process.exit(7);
  const authorization = `Basic ${Buffer.from(`opencode:${password}`).toString("base64")}`;
  const server = http
    .createServer((request, response) => {
      if (request.headers.authorization !== authorization) {
        response.writeHead(401).end();
        return;
      }
      response.setHeader("Content-Type", "application/json");
      if (request.url === "/api/info") {
        response.end(JSON.stringify({ version: "2.0.10", pid: process.pid }));
      } else if (request.url.startsWith("/api/session")) {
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
        response.writeHead(404).end();
      }
    })
    .listen(0, "127.0.0.1", () => {
      console.log(`server listening on http://127.0.0.1:${server.address().port}`);
    });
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
