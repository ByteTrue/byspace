import { createServer, type IncomingMessage, type ServerResponse } from "node:http";

interface Session {
  model: string;
  variant: string;
  agent: string;
  turn: number;
}

interface ControlRequest {
  model?: { providerID: string; id: string; variant?: string };
  agent?: string;
}

async function readControlRequest(request: IncomingMessage): Promise<ControlRequest> {
  const chunks: Buffer[] = [];
  for await (const chunk of request) chunks.push(Buffer.from(chunk));
  const raw = Buffer.concat(chunks).toString();
  return raw ? JSON.parse(raw) : {};
}

function updateControl(session: Session, action: string, body: ControlRequest): string | null {
  if (action === "model") {
    const model = body.model;
    if (!model || model.providerID !== "owned" || !["native-a", "native-b"].includes(model.id)) {
      return "Unknown controlled model";
    }
    session.model = model.id;
    session.variant = model.variant || "default";
  } else if (action === "agent") {
    const agent = body.agent;
    if (!agent || !["build", "plan"].includes(agent)) return "Unknown controlled agent";
    session.agent = agent;
  }
  return null;
}

/** Owned v2 HTTP/SSE boundary; never discovers or launches an installed OpenCode. */
export async function startOpenCodeControlPeer() {
  const streams = new Set<ServerResponse>();
  const sessions = new Map<string, Session>();
  let sequence = 0;
  let controlWrites = 0;
  const server = createServer(async (request, response) => {
    const url = new URL(request.url ?? "/", "http://127.0.0.1");
    const route = url.pathname;
    if (route === "/api/event") {
      response.writeHead(200, { "Content-Type": "text/event-stream" });
      response.write(": connected\n\n");
      streams.add(response);
      request.on("close", () => streams.delete(response));
      return;
    }
    const body = await readControlRequest(request);
    function reply(data: unknown) {
      response.writeHead(200, { "Content-Type": "application/json" });
      response.end(JSON.stringify({ data }));
    }
    if (route === "/api/model") {
      reply(
        ["native-a", "native-b"].map((id) => ({
          id,
          providerID: "owned",
          name: id,
          enabled: true,
          limit: { context: 200000 },
          variants: [{ id: "high" }],
          capabilities: { input: ["text"], tools: true },
        })),
      );
    } else if (route === "/api/provider") {
      reply([{ id: "owned", name: "Owned peer" }]);
    } else if (route === "/api/agent") {
      reply([
        { id: "build", name: "Build", mode: "primary" },
        { id: "plan", name: "Plan", mode: "primary" },
      ]);
    } else if (route === "/api/session" && request.method === "POST") {
      const id = `owned-${sessions.size + 1}`;
      sessions.set(id, { model: "native-a", variant: "default", agent: "build", turn: 0 });
      reply({ id });
    } else if (route === "/api/session/active") {
      reply({});
    } else if (route.startsWith("/api/session/")) {
      const [, , , id, action] = route.split("/");
      const session = sessions.get(id);
      if (!session) {
        response.writeHead(404).end();
        return;
      }
      if (!action && request.method === "GET") {
        reply({
          id,
          agent: session.agent,
          model: { providerID: "owned", id: session.model, variant: session.variant },
        });
        return;
      }
      if (["model", "agent"].includes(action) && request.method === "POST") {
        const error = updateControl(session, action, body);
        if (error) {
          response.writeHead(400).end(error);
          return;
        }
        controlWrites++;
      }
      const isList = ["message", "permission", "form"].includes(action);
      reply(isList ? [] : { id, outcome: "succeeded", time: { idle: session.turn } });
      if (action !== "prompt") return;
      session.turn++;
      const text = `Native opencode: model=${session.model}; agent=${session.agent}; variant=${session.variant}; turn=${session.turn}`;
      function publish(type: string, data: unknown) {
        const event = { type, durable: { aggregateID: id, seq: ++sequence }, data };
        for (const stream of streams) stream.write(`data: ${JSON.stringify(event)}\n\n`);
      }
      publish("session.execution.started", { sessionID: id });
      publish("message.updated", {
        info: { id: `message-${session.turn}`, sessionID: id, role: "assistant" },
      });
      publish("message.part.updated", {
        part: {
          id: `part-${session.turn}`,
          messageID: `message-${session.turn}`,
          sessionID: id,
          type: "text",
          text,
          time: { end: session.turn },
        },
      });
      publish("session.execution.succeeded", { sessionID: id });
    } else if (["/api/command", "/api/skill", "/api/session"].includes(route)) {
      reply([]);
    } else {
      response.writeHead(404).end(`Unexpected peer route: ${route}`);
    }
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  if (!address || typeof address === "string") throw new Error("Peer did not bind loopback");
  return {
    url: `http://127.0.0.1:${address.port}`,
    readState: () => ({
      sessions: Array.from(sessions.values(), ({ model, variant, agent, turn }) => ({
        model,
        variant,
        agent,
        turn,
      })),
      controlWrites,
    }),
    close: async () => {
      for (const stream of streams) stream.end();
      server.closeAllConnections();
      await new Promise<void>((resolve, reject) => {
        server.close((error) => {
          if (error) {
            reject(error);
            return;
          }
          resolve();
        });
      });
    },
  };
}
