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

test("only a mounted workspace guest receives its native events and navigation", async () => {
  const { window, messages } = render("http://wails.localhost", true);
  const bridge = window.paseoDesktop.browser;
  assert.equal(bridge.profilePartition, "persist:byspace-browser");
  assert.equal(bridge.executeAutomationCommand, undefined);
  assert.equal(bridge.ensureHostProxy, undefined);
  window.Event = Event;
  const frames = [];
  window.requestAnimationFrame = (f) => frames.push(f);
  window.devicePixelRatio = 1.5;
  const view = Object.assign(new EventTarget(), {
    src: "http://127.0.0.1:3000/",
    isConnected: true,
    parentElement: {
      style: { pointerEvents: "auto" },
      getBoundingClientRect: () => ({ left: 20, top: 30, right: 340, bottom: 230 }),
    },
    contains: (node) => node === view,
  });
  window.document.elementFromPoint = () => view;
  let attached;
  view.addEventListener("did-attach", () => {
    attached = bridge.registerAttachedBrowser({
      browserId: "one",
      serverId: "host",
      workspaceId: "ws",
      partition: bridge.profilePartition,
      webContentsId: view.getWebContentsId(),
    });
  });
  bridge.prepareGuest(view);
  frames.shift()();
  await Promise.resolve();
  const first = messages[0];
  assert.equal(first.command, "guest.attach");
  window.__byspaceReply({ id: first.id });
  await attached;
  frames.shift()();
  await Promise.resolve();
  assert.equal(messages.at(-1).args.left, 30);
  const flush = () => new Promise((resolve) => setImmediate(resolve));
  window.__byspaceReply({ id: messages.at(-1).id });
  await flush();
  assert.equal(messages.at(-1).command, "guest.navigate");
  assert.equal(messages.at(-1).args.url, view.src);
  window.__byspaceReply({ id: messages.at(-1).id, error: "Navigation cancelled" });
  await flush();
  const beforeRetry = messages.length;
  view.reload();
  await flush();
  assert.equal(messages.length, beforeRetry + 1);
  assert.equal(messages.at(-1).command, "guest.navigate");
  assert.equal(messages.at(-1).args.url, view.src);
  window.__byspaceReply({ id: messages.at(-1).id });
  await flush();
  const state = {
    webContentsId: first.args.webContentsId,
    url: "http://127.0.0.1:3000/",
    event: "did-navigate",
    back: true,
  };
  window.__byspaceReply({ event: "guest", value: { ...state, webContentsId: 999 } });
  assert.equal(view.canGoBack(), false);
  window.__byspaceReply({ event: "guest", value: state });
  assert.equal(view.getURL(), state.url);
  assert.equal(view.canGoBack(), true);
  view.reload();
  await flush();
  assert.equal(messages.at(-1).command, "guest.reload");
  const events = [];
  view.addEventListener("did-stop-loading", () => events.push("stopped"));
  view.addEventListener("did-fail-load", ({ errorCode }) => events.push(errorCode));
  window.__byspaceReply({ event: "guest", value: { ...state, event: "load-cancelled" } });
  window.__byspaceReply({
    event: "guest",
    value: { ...state, event: "did-fail-load", errorCode: -2 },
  });
  assert.deepEqual(events, ["stopped", -2]);
  view.isConnected = false;
  const closing = bridge.unregisterWorkspaceBrowser("one");
  frames.shift()();
  window.__byspaceReply({ id: messages.at(-1).id });
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(messages.at(-1).command, "guest.close");
  window.__byspaceReply({ id: messages.at(-1).id });
  await closing;
  assert.equal(messages.filter((m) => m.command === "guest.close").length, 1);
});

test("WebKit uses the app scheme and native platform only in the main frame", async () => {
  for (const [platform, mode] of [
    ["linux", "custom-linux"],
    ["darwin", "native-mac"],
  ]) {
    for (const [origin, main] of [
      ["wails://localhost", false],
      ["http://localhost", true],
      ["wails://localhost", true],
    ]) {
      const messages = [];
      const view = {
        location: { origin },
        webkit: {
          messageHandlers: {
            external: {
              postMessage(value) {
                messages.push(JSON.parse(value));
              },
            },
          },
        },
        addEventListener() {},
        document: { addEventListener() {} },
      };
      view.window = view;
      view.top = main ? view : {};
      vm.runInNewContext(script.replace("__BYSPACE_PLATFORM__", platform), view);
      if (!main || origin !== "wails://localhost") {
        assert.equal(view.paseoDesktop, undefined);
        continue;
      }
      assert.equal(view.paseoDesktop.platform, platform);
      assert.equal(view.paseoDesktop.windowChromeMode, mode);
      const reply = view.paseoDesktop.invoke("desktop_daemon_status");
      assert.equal(messages[0].command, "desktop_daemon_status");
      view.__byspaceReply({ id: messages[0].id, value: "running" });
      assert.equal(await reply, "running");
    }
  }
});

test("dictation release cannot overtake a pending output mute", async () => {
  const { window, messages } = render("http://wails.localhost", true);
  const mute = (muted) => window.paseoDesktop.invoke("set_output_mute_desired", { muted });
  const started = mute(true);
  const stopped = mute(false);
  assert.equal(messages.length, 1);
  assert.equal(messages[0].args.muted, true);
  window.__byspaceReply({ id: messages[0].id });
  await started;
  await Promise.resolve();
  assert.equal(messages[1].args.muted, false);
  window.__byspaceReply({ id: messages[1].id });
  await stopped;
});

test("a notification opens its original target once, in the sending window only", async () => {
  const { window, messages } = render("http://wails.localhost", true);
  const other = render("http://wails.localhost", true).window;
  const taps = [];
  let focusCount = 0;
  window.focus = () => focusCount++;
  const shown = [];
  window.Notification = class extends EventTarget {
    static permission = "denied";
    constructor(title, options) {
      super();
      this.title = title;
      Object.assign(this, structuredClone(options));
      shown.push(this);
    }
  };
  const { notification, events } = window.paseoDesktop;
  events.on("notification-click", ({ data }) => taps.push(data));
  other.paseoDesktop.events.on("notification-click", () => assert.fail("wrong window"));
  assert.equal(await notification.sendNotification("Denied"), false);
  assert.equal(shown.length, 0);

  window.Notification.permission = "granted";
  const data = { serverId: "local", agentId: "a" };
  const send = notification.sendNotification({ title: "Done", data });
  if (messages.length) {
    assert.equal(messages[0].command, "get_desktop_settings");
    window.__byspaceReply({ id: messages[0].id, value: { notifications: { playSound: false } } });
  }
  assert.equal(await send, true);
  data.agentId = "b";
  shown[0].dispatchEvent(new Event("click"));
  shown[0].dispatchEvent(new Event("click"));
  assert.deepEqual(taps, [{ serverId: "local", agentId: "a" }]);
  assert.equal(focusCount, 1);
  assert.equal(shown[0].silent, true);
});

test(
  "service dialog remembers either explicit choice and treats Escape as dismissal",
  {
    skip: !process.env.CHROMIUM,
  },
  async () => {
    const { chromium } = await import("playwright");
    const browser = await chromium.launch({
      executablePath: process.env.CHROMIUM,
      args: ["--disable-background-networking", "--host-resolver-rules=MAP * ~NOTFOUND"],
    });
    try {
      const page = await browser.newPage();
      await page.route("**/*", (route) =>
        route.fulfill({ contentType: "text/html", body: "<body></body>" }),
      );
      await page.goto("http://wails.localhost");
      await page.evaluate(() => {
        window.chrome.webview = { postMessage() {} };
      });
      await page.addScriptTag({ content: script });
      for (const choice of ["External", "Internal", "Escape"]) {
        const result = page.evaluate(() =>
          window.paseoDesktop.dialog.askWithCheckbox("Open <test>?", {
            title: "Browser",
            okLabel: "Internal",
            cancelLabel: "External",
            checkboxLabel: "Remember",
          }),
        );
        await page.getByRole("checkbox", { name: "Remember" }).check({ timeout: 2000 });
        if (choice === "Escape") await page.keyboard.press("Escape");
        else await page.getByRole("button", { name: choice }).click();
        const answer = await result;
        assert.equal(answer.confirmed, choice === "Internal");
        assert.equal(answer.dontAskAgain, choice !== "Escape");
        assert.equal(Boolean(answer.dismissed), choice === "Escape");
      }
    } finally {
      await browser.close();
    }
  },
);

test("desktop prompts follow the active renderer language without changing URL text", async () => {
  const { window, messages } = render("http://wails.localhost", true);
  for (const lang of ["zh-CN", "en"]) {
    window.document.documentElement = { lang };
    const url = "http://127.0.0.1:3456/Local";
    const opening = window.paseoDesktop.opener.openUrl(url);
    const request = messages.at(-1);
    assert.equal(request.language, lang);
    assert.equal(request.args.url, url);
    window.__byspaceReply({ id: request.id });
    await opening;
  }
});
