import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";

const source = readFileSync(new URL("preload.js", import.meta.url), "utf8").replace(
  "__BYSPACE_PLATFORM__",
  "windows",
);

function desktop() {
  const messages = [];
  const handlers = {};
  function addEventListener(event, callback) {
    handlers[event] = callback;
  }
  const window = {
    addEventListener,
    chrome: {
      webview: {
        postMessage(value) {
          messages.push(JSON.parse(value).command);
        },
      },
    },
  };
  window.top = window;
  runInNewContext(source, {
    window,
    document: { addEventListener },
    location: { origin: "http://wails.localhost" },
  });
  const keydown = (overrides = {}) => {
    let prevented = false;
    handlers.keydown({
      ctrlKey: true,
      shiftKey: true,
      key: "n",
      preventDefault() {
        prevented = true;
      },
      ...overrides,
    });
    return prevented;
  };
  return { host: window.paseoDesktop, messages, keydown, handlers };
}

test("Windows leaves caption drag and menus to Wails", () => {
  const { host, handlers, messages } = desktop();
  assert.equal(host.windowChromeMode, "native-windows");
  handlers.mousedown({ button: 0, detail: 2, target: { closest: () => true } });
  assert.deepEqual(messages, []);
});

test("Ctrl+Shift+N opens one window even with Caps Lock and key repeat", async () => {
  const { host, messages, keydown } = desktop();
  assert.equal(keydown(), true);
  assert.equal(keydown({ key: "N", repeat: true }), true);
  assert.equal(keydown({ key: "N" }), true);
  for (const event of [
    { ctrlKey: false },
    { shiftKey: false },
    { altKey: true },
    { isComposing: true },
    { defaultPrevented: true },
  ])
    assert.equal(keydown(event), false);
  await host.menu.setCapturingShortcut(true);
  assert.equal(keydown(), false);
  assert.deepEqual(messages, ["openNew", "openNew"]);
});
