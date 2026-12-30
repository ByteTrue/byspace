import { test } from "node:test";
import assert from "node:assert/strict";
import vm from "node:vm";
import { readFileSync } from "node:fs";

const script = readFileSync(new URL("preload.js", import.meta.url), "utf8");

function render(origin, main) {
  const messages = [];
  const window = {
    location: { origin },
    chrome: { webview: { postMessage: (value) => messages.push(JSON.parse(value)) } },
    addEventListener() {},
    document: { addEventListener() {} },
  };
  window.top = main ? window : {};
  window.window = window;
  vm.runInNewContext(script, window);
  return { window, messages };
}

test("only the embedded top-level Expo renderer gets the desktop bridge", async () => {
  const local = "http://wails.localhost";
  for (const [origin, main] of [
    [local, false],
    ["http://localhost", true],
    ["https://example.org", true],
  ]) {
    assert.equal(render(origin, main).window.paseoDesktop, undefined);
  }
  const { window, messages } = render(local, true);
  const bridge = window.paseoDesktop;
  const reply = bridge.invoke("desktop_daemon_status");
  const request = messages.at(-1);
  assert.equal(request.command, "desktop_daemon_status");
  window.__byspaceReply({ id: request.id, value: { status: "running" } });
  assert.equal((await reply).status, "running");
  const received = [];
  const remove = bridge.events.on("local-daemon-transport-event", (event) =>
    received.push(event.kind),
  );
  window.__byspaceReply({ event: "local-daemon-transport-event", value: { kind: "open" } });
  remove();
  window.__byspaceReply({ event: "local-daemon-transport-event", value: { kind: "close" } });
  assert.deepEqual(received, ["open"]);
});

test("transport sends are ordered despite asynchronous WebView2 replies", async () => {
  const { window, messages } = render("http://wails.localhost", true);
  const send = (text) =>
    window.paseoDesktop.invoke("send_local_daemon_transport_message", { sessionId: "a", text });
  const a = send("first");
  const b = send("second");
  assert.equal(messages.length, 1);
  window.__byspaceReply({ id: messages[0].id });
  await a;
  await Promise.resolve();
  assert.equal(messages[1].args.text, "second");
  window.__byspaceReply({ id: messages[1].id });
  await b;
});

test("native drops resolve only the matching files and preserve the DOM drop zone", async () => {
  const { window } = render("http://wails.localhost", true);
  const utils = window.paseoDesktop.webUtils;
  const file = { name: "notes.txt" };
  const attrs = new Map();
  const zone = {
    setAttribute: (key, value) => attrs.set(key, value),
    getAttribute: (key) => attrs.get(key),
    removeAttribute: (key) => attrs.delete(key),
  };
  const event = { currentTarget: zone, clientX: 42, clientY: 12, isTrusted: true };
  window.setTimeout = setTimeout;
  window.clearTimeout = clearTimeout;
  window.crypto = crypto;
  window.chrome.webview.postMessageWithAdditionalObjects = (message, files) => {
    assert.equal(message, "file:drop:42:12");
    assert.equal(files[0], file);
    window.__byspaceReply({
      event: "drop",
      value: { token: attrs.get("data-byspace-drop"), paths: ["C:\\project\\notes.txt"] },
    });
  };
  await utils.prepareDrop(event, [file]);
  assert.equal(utils.getPathForFile(file), "C:\\project\\notes.txt");
  assert.equal(utils.getPathForFile({ name: "notes.txt" }), "");
  assert.equal(attrs.size, 0);
});
