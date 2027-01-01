// One OpenCode location may host many agents. A registration only makes a
// definition available. Both discovery and execution need a live binding.
export default {
  id: "byspace",
  async setup(context) {
    const sessions = new Map();
    const names = new Set();
    const registrations = [];
    let registering = Promise.resolve();
    const toolName = (name) => "byspace_" + name;
    const scope = (input) => {
      const s = sessions.get(input.sessionID);
      if (!s || s.binding !== input.binding) throw new Error("Inactive BySpace session");
      return s;
    };
    function close(s) {
      s.wake?.();
      for (const pending of s.calls.values()) pending.reject(new Error("BySpace turn ended"));
      s.calls.clear();
    }
    function enqueue(s, message) {
      s.queue.push(message);
      s.wake?.();
    }
    async function register(tool) {
      const name = toolName(tool.name);
      if (names.has(name)) return;
      const registration = await context.tool.transform((editor) => {
        editor.add({
          name,
          description: tool.description,
          input: tool.inputSchema,
          options: { codemode: false },
          async execute(input, call) {
            const s = sessions.get(call.sessionID);
            if (!s?.allowed.has(name)) throw new Error("Unavailable BySpace tool");
            if (context.permission?.assert) {
              await context.permission.assert({
                sessionID: call.sessionID,
                agent: call.agent,
                action: name,
                resources: ["*"],
                save: ["*"],
                metadata: { input, byspaceDispatch: s.dispatch },
                source: { type: "tool", messageID: call.messageID, id: call.id },
              });
            }
            if (sessions.get(call.sessionID) !== s || call.signal?.aborted)
              throw new Error("BySpace turn ended");
            const id = call.id;
            if (!id || s.calls.has(id)) throw new Error("Invalid BySpace tool ID");
            const abort = () => {
              if (!s.calls.has(id)) return;
              s.calls.get(id).reject(new Error("BySpace tool cancelled"));
              s.calls.delete(id);
              enqueue(s, { id, cancel: true });
            };
            call.signal?.addEventListener("abort", abort, { once: true });
            try {
              const reply = await new Promise((resolve, reject) => {
                s.calls.set(id, { resolve, reject });
                enqueue(s, { id, name: tool.name, args: input ?? {} });
              });
              if (reply.isError) throw new Error(reply.content[0].text);
              return {
                content: reply.content.map((part) =>
                  part.type === "image"
                    ? {
                        type: "file",
                        mime: part.mimeType,
                        uri: "data:" + part.mimeType + ";base64," + part.data,
                      }
                    : part,
                ),
                metadata: { byspaceTool: tool.name },
              };
            } finally {
              call.signal?.removeEventListener("abort", abort);
            }
          },
        });
      });
      registrations.push(registration);
      names.add(name);
    }
    const handlers = {
      bind(input) {
        const next = registering
          .catch(() => {})
          .then(async () => {
            const previous = sessions.get(input.sessionID);
            if (previous && previous.binding !== input.binding) throw new Error("Session in use");
            if (!previous) {
              for (const tool of input.tools) await register(tool);
              sessions.set(input.sessionID, {
                binding: input.binding,
                dispatch: input.dispatch,
                queue: [],
                calls: new Map(),
                allowed: new Set(input.tools.map((tool) => toolName(tool.name))),
              });
            }
            return { ok: true };
          });
        registering = next;
        return next;
      },
      async poll(input) {
        const s = scope(input);
        if (!s.queue.length) {
          let timer;
          await new Promise((resolve) => {
            s.wake = resolve;
            timer = setTimeout(() => s.wake?.(), 2500);
          });
          clearTimeout(timer);
          s.wake = undefined;
        }
        return { calls: s.queue.splice(0) };
      },
      async reply(input) {
        const s = scope(input);
        s.calls.get(input.id)?.resolve(input);
        s.calls.delete(input.id);
        return { ok: true };
      },
      async unbind(input) {
        close(scope(input));
        sessions.delete(input.sessionID);
        return { ok: true };
      },
    };
    const schema = { type: "object", additionalProperties: true };
    const methods = Object.fromEntries(
      Object.keys(handlers).map((name) => [name, { input: schema, output: schema }]),
    );
    const rpc = await context.rpc.register(
      { id: "byspace.session", methods, events: {} },
      handlers,
    );
    const filter = async (input) => {
      const s = sessions.get(input.sessionID);
      for (const name of names) if (!s?.allowed.has(name)) delete input.tools[name];
    };
    const hooks = await Promise.all(
      ["context", "compaction"].map((event) => context.session.hook(event, filter)),
    );
    return async () => {
      for (const s of sessions.values()) close(s);
      sessions.clear();
      for (const item of [...hooks, rpc, ...registrations]) await item.dispose();
    };
  },
};
