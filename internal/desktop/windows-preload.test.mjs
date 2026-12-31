import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";

const source = readFileSync(new URL("preload.js", import.meta.url), "utf8").replace(
  "__BYSPACE_PLATFORM__",
  "windows",
);

function desktop(runtime = {}, Notification) {
  const messages = [];
  const handlers = {};
  function addEventListener(event, callback) {
    handlers[event] = callback;
  }
  const window = {
    focus() {},
    Notification,
    addEventListener,
    chrome: {
      webview: {
        postMessage(value) {
          const { command, id } = JSON.parse(value);
          messages.push(command);
          if (command === "get_desktop_settings") {
            queueMicrotask(() =>
              window.__byspaceReply({
                id,
                value: { notifications: { playSound: false } },
              }),
            );
          }
        },
      },
    },
  };
  window.top = window;
  runInNewContext(source.replace('import("/wails/runtime.js")', "Promise.resolve(runtime)"), {
    runtime,
    Notification,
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

const settle = () => new Promise((resolve) => setImmediate(resolve));

test("Windows zoom keys follow capture in the sending window only", async () => {
  const calls = [];
  const a = desktop({
    Window: {
      ZoomIn: () => calls.push("in"),
      ZoomOut: () => calls.push("out"),
      ZoomReset: () => calls.push("reset"),
    },
  });
  const b = desktop({ Window: { ZoomIn: () => calls.push("other") } });
  const key = (key) => ({ key, shiftKey: false, isTrusted: true });
  await a.host.menu.setCapturingShortcut(true);
  for (const k of ["=", "-", "0"]) assert.equal(a.keydown(key(k)), false);
  assert.equal(b.keydown(key("=")), true);
  await a.host.menu.setCapturingShortcut(false);
  for (const k of ["=", "-", "0"]) assert.equal(a.keydown(key(k)), true);
  for (const modifier of [
    { key: "p" },
    { altKey: true },
    { metaKey: true },
    { isTrusted: false },
    { isComposing: true },
    { defaultPrevented: true },
    { ctrlKey: false },
    { shiftKey: true },
  ]) {
    assert.equal(a.keydown({ ...key("="), ...modifier }), false);
  }
  await settle();
  assert.deepEqual(calls, ["other", "in", "out", "reset"]);
  assert.deepEqual(a.messages, []);
});

test("Windows notification restores only its originating window on trusted click", async () => {
  const calls = [];
  const shown = [];
  class Notice {
    static permission = "granted";
    constructor(title, options) {
      this.data = options.data;
      shown.push(this);
    }
    addEventListener(type, fn, options) {
      assert.equal(type, "click");
      assert.equal(options.once, true);
      this.click = fn;
    }
  }
  let minimized = true;
  const a = desktop(
    {
      Window: {
        IsMinimised: () => minimized,
        UnMinimise: () => calls.push("restore"),
        Focus: () => calls.push("focus"),
      },
    },
    Notice,
  );
  const b = desktop({ Window: { Focus: () => calls.push("other") } }, Notice);
  b.host.events.on("notification-click", () => assert.fail("wrong window"));
  a.host.events.on("notification-click", ({ data }) => calls.push(data.name));
  for (const [trusted, name] of [
    [false, "synthetic"],
    [true, "first"],
    [true, "second"],
  ]) {
    await a.host.notification.sendNotification({
      title: "Sample",
      data: { name },
    });
    shown.at(-1).click({ isTrusted: trusted });
    await settle();
    if (trusted) minimized = false;
  }
  assert.deepEqual(calls, ["restore", "focus", "first", "focus", "second"]);
});
