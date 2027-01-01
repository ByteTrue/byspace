import assert from "node:assert/strict";
import test from "node:test";
import plugin from "./opencode_tools.mjs";

test("OpenCode scopes discovery, execution, cancellation and cleanup by session", async () => {
  const definitions = {},
    hooks = {};
  let rpc;
  const handle = { dispose() {} };
  const dispose = await plugin.setup({
    rpc: {
      register(_, handlers) {
        rpc = handlers;
        return handle;
      },
    },
    session: {
      hook(event, fn) {
        hooks[event] = fn;
        return handle;
      },
    },
    tool: {
      transform(fn) {
        fn({
          add(tool) {
            definitions[tool.name] = tool;
          },
        });
        return handle;
      },
    },
  });
  const first = { sessionID: "one", binding: "first", tools: [{ name: "list_profiles" }] };
  const second = { sessionID: "two", binding: "second", tools: [{ name: "list_schedules" }] };
  await Promise.all([rpc.bind(first), rpc.bind(second)]);
  for (const hook of Object.values(hooks)) {
    const tools = { ...definitions, read: {} };
    await hook({ sessionID: "two", tools });
    assert.deepEqual(Object.keys(tools).sort(), ["byspace_list_schedules", "read"]);
  }
  const run = definitions.byspace_list_profiles.execute;
  await assert.rejects(run({}, { sessionID: "two", id: "a" }), /Unavailable/);
  const result = run({}, { sessionID: "one", id: "a" });
  assert.deepEqual((await rpc.poll(first)).calls, [{ id: "a", name: "list_profiles", args: {} }]);
  await rpc.reply({ ...second, id: "a", content: [] });
  const content = [{ type: "text", text: "ok" }];
  await rpc.reply({ ...first, id: "a", content });
  assert.deepEqual((await result).content, content);
  const controller = new AbortController();
  const pending = run({}, { sessionID: "one", id: "b", signal: controller.signal });
  controller.abort();
  await assert.rejects(pending, /cancelled/);
  assert.deepEqual((await rpc.poll(first)).calls.at(-1), { id: "b", cancel: true });
  const unfinished = run({}, { sessionID: "one", id: "c" });
  await rpc.unbind(first);
  await assert.rejects(unfinished, /ended/);
  await assert.rejects(run({}, { sessionID: "one", id: "d" }), /Unavailable/);
  await dispose();
});
