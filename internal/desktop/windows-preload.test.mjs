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
  const captureStates = [];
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
          if (command === "setCapturingShortcut") {
            captureStates.push(JSON.parse(value).args.enabled);
            queueMicrotask(() => window.__byspaceReply({ id, value: null }));
          }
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
    setTimeout,
    clearTimeout,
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
  const menuClick = (value) => window.__byspaceReply({ event: "desktop-zoom", value });
  return { host: window.paseoDesktop, messages, keydown, handlers, menuClick, captureStates };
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
  assert.deepEqual(messages, ["openNew", "openNew", "setCapturingShortcut"]);
});

const settle = () => new Promise((resolve) => setImmediate(resolve));

test("Windows zoom keys follow capture in the sending window only", async () => {
  const calls = [];
  const a = desktop({
    Window: {
      GetZoom: () => 1,
      SetZoom: (value) => calls.push(value),
    },
  });
  const b = desktop({ Window: { GetZoom: () => 1, SetZoom: () => calls.push("other") } });
  const key = (value) => ({ key: value, shiftKey: false, isTrusted: true });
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
  assert.deepEqual(calls, ["other", Math.sqrt(1.2), 1 / Math.sqrt(1.2), 1]);
  assert.deepEqual(a.messages, ["setCapturingShortcut", "setCapturingShortcut"]);
  a.handlers.pageshow();
  await settle();
  assert.deepEqual(a.captureStates, [true, false, false]);
  assert.deepEqual(b.captureStates, []);
});

test("Windows waits for notification display and reports asynchronous errors", async () => {
  for (const outcome of ["error", "show", "close"]) {
    let notice;
    class Notice extends EventTarget {
      static permission = "granted";
      constructor() {
        super();
        notice = this;
      }
    }
    const { host } = desktop({}, Notice);
    let result;
    const sent = host.notification.sendNotification("Test").then((value) => {
      result = value;
      return value;
    });
    await settle();
    assert.equal(result, undefined);
    notice.dispatchEvent(new Event(outcome));
    await sent;
    assert.equal(result, outcome === "show");
  }
});

test("Windows times out when the notification never reports delivery", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  class SilentNotice extends EventTarget {
    static permission = "granted";
  }
  const { host } = desktop({}, SilentNotice);
  const sent = host.notification.sendNotification("Test");
  await settle();
  t.mock.timers.tick(5000);
  assert.equal(await sent, false);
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
      assert.equal(options.once, true);
      if (type === "show") queueMicrotask(fn);
      if (type === "click") this.click = fn;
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

test("Windows menu and keyboard share half-level steps below 100% and reset", async () => {
  let factor = 1;
  const a = desktop({
    Window: {
      ZoomOut: () => (factor = Math.max(1, factor - 0.05)),
      GetZoom: async () => factor,
      SetZoom: async (value) => (factor = value),
    },
  });
  a.keydown({ key: "-", shiftKey: false, isTrusted: true });
  await settle();
  assert.equal(factor, 1 / Math.sqrt(1.2));
  a.menuClick("ZoomOut");
  await settle();
  assert.ok(Math.abs(factor - 1 / 1.2) < 1e-12);
  await a.host.menu.setCapturingShortcut(true);
  for (const action of ["ZoomIn", "ZoomOut", "ZoomReset"]) a.menuClick(action);
  await a.host.menu.setCapturingShortcut(false);
  await settle();
  assert.ok(Math.abs(factor - 1 / 1.2) < 1e-12);
  a.menuClick("ZoomReset");
  await settle();
  assert.equal(factor, 1);
  a.menuClick("ZoomIn");
  a.menuClick("ZoomIn");
  await settle();
  assert.ok(Math.abs(factor - 1.2) < 1e-12);
});
