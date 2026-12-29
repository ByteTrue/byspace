// Minimal workers-go bootstrap for go_js_wasm_exec.
globalThis.context = { binding: {}, env: {}, ctx: {} };
globalThis.tryCatch = (fn) => {
  try {
    return { result: fn() };
  } catch (error) {
    return { error };
  }
};

globalThis.newTestRegistry = () => {
  const tags = new Map();
  return {
    socket(role, id) {
      const socket = {
        value: JSON.stringify({ role, connectionId: id, serverId: "test" }),
        readyState: 1,
        sent: [],
        serializeAttachment(value) {
          this.value = value;
        },
        deserializeAttachment() {
          return this.value;
        },
        close(code) {
          this.code = code;
          this.readyState = 2;
        },
        send(value) {
          this.sent.push(value);
        },
      };
      const tag = id ? role + ":" + id : "server-control";
      if (!tags.has(tag)) tags.set(tag, []);
      tags.get(tag).push(socket);
      return socket;
    },
    getWebSockets(tag) {
      return tags.get(tag) ?? [];
    },
  };
};
