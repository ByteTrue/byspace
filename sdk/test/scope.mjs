import assert from "node:assert/strict";

// Fixture administration only. Production operations run through the installed SDK package.
export async function openScopeController(url) {
  const socket = new WebSocket(url);
  const requests = new Map();
  function receive(requestId, send) {
    const result = Promise.withResolvers();
    requests.set(requestId, result.resolve);
    send();
    return result.promise;
  }
  socket.addEventListener("message", ({ data }) => {
    if (typeof data !== "string") return;
    const frame = JSON.parse(data);
    if (frame.type !== "session") return;
    const { type, payload } = frame.message;
    const id = type === "status" && payload.status === "server_info" ? "hello" : payload?.requestId;
    const resolve = requests.get(id);
    if (!resolve) return;
    requests.delete(id);
    resolve({ type, payload });
  });
  const close = () => socket.close();
  try {
    await receive("hello", () =>
      socket.addEventListener(
        "open",
        () => {
          socket.send(
            JSON.stringify({
              type: "hello",
              protocolVersion: 1,
              clientId: crypto.randomUUID(),
              clientType: "web",
            }),
          );
        },
        { once: true },
      ),
    );
  } catch (error) {
    close();
    throw error;
  }
  async function request(type, fields) {
    const requestId = crypto.randomUUID();
    const result = await receive(requestId, () =>
      socket.send(
        JSON.stringify({
          type: "session",
          message: { type: `${type}.request`, requestId, ...fields },
        }),
      ),
    );
    assert.equal(result.type, `${type}.response`);
    return result.payload;
  }
  return {
    /** @returns {Promise<string[]>} */
    async sessions() {
      const { sessions } = await request("daemon.clients.list", {});
      return sessions
        .filter(({ isCurrentSession }) => !isCurrentSession)
        .map(({ sessionId }) => sessionId);
    },
    async grant(sessionId, projectId, workspaceId, cwd) {
      const result = await request("access.session.set_scope", {
        sessionId,
        scope: { projectIds: [projectId], workspaceIds: [workspaceId], pathPrefixes: [cwd] },
      });
      assert.equal(result.updated, true);
    },
    close,
  };
}
