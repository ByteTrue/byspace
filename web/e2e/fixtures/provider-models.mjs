import { readFileSync } from "node:fs";
import { createInterface } from "node:readline";

for await (const line of createInterface({ input: process.stdin })) {
  const { id, type } = JSON.parse(line);
  const models = JSON.parse(readFileSync(process.argv[2], "utf8"));
  const data =
    type === "get_available_models"
      ? { models: models.map((name) => ({ id: name, name, provider: "fixture" })) }
      : {
          sessionId: "catalog-only",
          messageCount: 0,
          pendingMessageCount: 0,
          isStreaming: false,
          isCompacting: false,
        };
  if (!models.length) process.exit(1);
  process.stdout.write(
    JSON.stringify({ id, type: "response", command: type, success: true, data }) + "\n",
  );
}
