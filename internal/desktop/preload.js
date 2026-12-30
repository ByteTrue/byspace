// Installed only in the desktop export, before Expo evaluates platform gates.
(() => {
  if (
    window.top !== window ||
    location.origin !== "http://wails.localhost" ||
    !window.chrome?.webview
  )
    return;
  // WebView2's native postMessage has one argument and requires its receiver.
  const sendNative = window.chrome.webview.postMessage.bind(window.chrome.webview);
  const pending = new Map();
  const listeners = new Map();
  let seq = 0;
  const sessions = new Map();
  function invoke(command, args = {}) {
    // Wails dispatches raw messages concurrently. Preserve FIFO within
    // each session without making other windows wait for this one.
    if (!args?.sessionId || !command.includes("local_daemon_transport")) {
      return post(command, args);
    }
    const key = args.sessionId;
    const dispatch = () => post(command, args);
    const previous = sessions.get(key);
    const request = previous ? previous.then(dispatch, dispatch) : dispatch();
    sessions.set(key, request);
    const release = () => {
      if (sessions.get(key) === request) sessions.delete(key);
    };
    request.then(release, release);
    return request;
  }
  function post(command, args) {
    return new Promise((resolve, reject) => {
      if (command === "write_attachment_bytes" && ArrayBuffer.isView(args.bytes)) {
        args = { ...args, bytes: Array.from(args.bytes) };
      }
      const id = ++seq;
      pending.set(id, { resolve, reject });
      try {
        sendNative(JSON.stringify({ id, command, args }));
      } catch (e) {
        pending.delete(id);
        reject(e);
      }
    });
  }
  function on(name, callback) {
    if (!listeners.has(name)) listeners.set(name, new Set());
    const set = listeners.get(name);
    set.add(callback);
    return () => set.delete(callback);
  }
  window.__byspaceReply = ({ id, event, value, error }) => {
    if (event) {
      for (const callback of listeners.get(event) ?? []) callback(value);
      return;
    }
    const request = pending.get(id);
    if (!request) return;
    pending.delete(id);
    if (error) request.reject(new Error(error));
    else request.resolve(value);
  };
  const action = (name) => (args) => invoke(name, args);
  const current = {
    minimize: action("minimize"),
    close: action("close"),
    toggleMaximize: action("toggleMaximize"),
    isMaximized: action("isMaximized"),
    isFullscreen: action("isFullscreen"),
    setFullscreen: (enabled) => invoke("setFullscreen", { enabled }),
    updateChrome: action("updateChrome"),
    setBadgeCount: (count) => invoke("setBadgeCount", { count }),
    onResized: (callback) => on("resized", callback),
  };
  let capturing = false;
  window.addEventListener("keydown", (e) => {
    if (capturing || e.isComposing || e.defaultPrevented || !e.ctrlKey || e.altKey) return;
    if (e.key === "N" && e.shiftKey) {
      e.preventDefault();
      void invoke("openNew");
    }
  });
  document.addEventListener("mousedown", (e) => {
    if (e.button !== 0 || !e.target.closest("[data-window-drag-region]")) return;
    if (e.detail === 2) void current.toggleMaximize();
    else sendNative("wails:drag");
  });
  const droppedPaths = new WeakMap();
  function prepareDrop(event, files) {
    const zone = event.currentTarget;
    const webview = window.chrome.webview;
    if (!event.isTrusted || !zone || !files.length || !webview.postMessageWithAdditionalObjects)
      return;
    const token = crypto.randomUUID();
    zone.setAttribute("data-file-drop-target", "");
    zone.setAttribute("data-byspace-drop", token);
    let complete;
    const resolved = new Promise((resolve) => {
      complete = resolve;
    });
    // On systems without a native File path use the existing byte upload.
    const finish = () => {
      clearTimeout(timer);
      remove();
      if (zone.getAttribute("data-byspace-drop") === token) {
        zone.removeAttribute("data-file-drop-target");
        zone.removeAttribute("data-byspace-drop");
      }
      complete();
    };
    const timer = setTimeout(finish, 1500);
    const remove = on("drop", (data) => {
      if (data.token !== token) return;
      if (data.paths.length === files.length) {
        files.forEach((file, i) => {
          const path = data.paths[i];
          if (path.split("\\").at(-1) === file.name) droppedPaths.set(file, path);
        });
      }
      finish();
    });
    try {
      webview.postMessageWithAdditionalObjects(
        `file:drop:${Math.round(event.clientX)}:${Math.round(event.clientY)}`,
        files,
      );
    } catch {
      finish();
    }
    return resolved;
  }
  window.paseoDesktop = {
    webUtils: { prepareDrop, getPathForFile: (file) => droppedPaths.get(file) ?? "" },
    platform: "win32",
    windowChromeMode: "custom-windows",
    invoke,
    events: { on },
    window: { getCurrentWindow: () => current, openNew: action("openNew") },
    getPendingOpenProject: action("pendingProject"),
    agentNavigation: { ready: action("navigationReady") },
    dialog: {
      open: action("openDialog"),
      ask: (message, options) => invoke("ask", { ...options, message }),
      askWithCheckbox: (message, options) => invoke("askWithCheckbox", { ...options, message }),
    },
    notification: {
      isSupported: async () => "Notification" in window,
      sendNotification: async (payload) => {
        if (!("Notification" in window)) return false;
        if (Notification.permission === "default") await Notification.requestPermission();
        if (Notification.permission !== "granted") return false;
        const { title, body, data } = typeof payload === "string" ? { title: payload } : payload;
        const notification = new Notification(title, { body, data });
        notification.addEventListener("click", () => window.focus());
        return true;
      },
    },
    opener: { openUrl: (url) => invoke("openUrl", { url }) },
    editor: {
      listTargets: action("listTargets"),
      openTarget: action("openTarget"),
      openDefaultApp: action("openDefaultApp"),
    },
    menu: {
      setCapturingShortcut: async (value) => {
        capturing = value;
      },
    },
  };
})();
