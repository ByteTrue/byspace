import { createClient } from "./client.js";

const client = createClient(process.env.BYSPACE_SDK_URL ?? "ws://127.0.0.1:6867/ws");

try {
  await client.connect();
  const agent = await client.agents.create({
    config: {
      provider: process.env.BYSPACE_SDK_PROVIDER ?? "codex/gpt-5.5",
    },
    cwd: process.cwd(),
    prompt:
      process.env.BYSPACE_SDK_PROMPT ?? "Inspect this repository and name the next useful task.",
  });

  const result = await agent.waitForFinish();
  if (result.status !== "idle") {
    throw new Error(result.error ?? `Agent stopped with status: ${result.status}`);
  }

  console.log(result.lastMessage ?? "Turn finished without a text reply.");
} finally {
  await client.close();
}
