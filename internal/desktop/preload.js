// Installed only in the desktop export, before Expo evaluates platform gates.
(() => {
  const platform = "__BYSPACE_PLATFORM__";
  const webkit = platform === "linux" || platform === "darwin";
  const native = webkit ? window.webkit?.messageHandlers?.external : window.chrome?.webview;
  const origin = webkit ? "wails://localhost" : "http://wails.localhost";
  if (window.top !== window || location.origin !== origin || !native?.postMessage) return;
  const sendNative = native.postMessage.bind(native);
  const pending = new Map();
  const listeners = new Map();
  let seq = 0;
  const sessions = new Map();
  function invoke(command, args = {}) {
    // Wails dispatches raw messages concurrently. Preserve FIFO within
    // each session without making other windows wait for this one.
    const output =
      command === "set_output_mute_desired" ||
      command === "setBadgeCount" ||
      command === "setCapturingShortcut";
    if (!output && (!args?.sessionId || !command.includes("local_daemon_transport"))) {
      return post(command, args);
    }
    const key = output ? command : "session:" + args.sessionId;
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
        sendNative(JSON.stringify({ id, command, args, language: document.documentElement?.lang }));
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
  // The runtime's default Window is bound to this webview. Never look up a
  // window by name, notification data, or the active desktop window.
  const currentWindow = async () => (await import("/wails/runtime.js")).Window;
  let capturing = false;
  // Electron half-levels are multiplicative. Wails ZoomOut clamps at 1.
  // Serialize read/modify/write for key repeats and menu clicks alike.
  let zoomQueue = Promise.resolve();
  function adjustZoom(direction) {
    if (capturing || !["ZoomIn", "ZoomOut", "ZoomReset"].includes(direction)) return;
    zoomQueue = zoomQueue
      .then(async () => {
        const win = await currentWindow();
        let factor = 1;
        if (direction !== "ZoomReset") {
          const previous = await win.GetZoom();
          if (!Number.isFinite(previous) || previous <= 0) return undefined;
          const step = Math.sqrt(1.2);
          factor = direction === "ZoomIn" ? previous * step : previous / step;
        }
        if (!capturing) await win.SetZoom(Math.min(5, Math.max(0.25, factor)));
        return undefined;
      })
      .catch(() => console.warn("Window zoom unavailable"));
  }
  function zoomShortcut(e) {
    if (e.key === "+") return "ZoomIn";
    if (e.shiftKey) return null;
    if (e.key === "=") return "ZoomIn";
    if (e.key === "-") return "ZoomOut";
    if (e.key === "0") return "ZoomReset";
    return null;
  }
  if (platform === "windows") {
    on("desktop-zoom", adjustZoom);
    // A reload may interrupt the recorder before its cleanup callback runs.
    window.addEventListener("pageshow", () => {
      if (!capturing) void invoke("setCapturingShortcut", { enabled: false });
    });
  }
  window.addEventListener("keydown", (e) => {
    if (
      capturing ||
      e.isComposing ||
      e.defaultPrevented ||
      !(platform === "darwin" ? e.metaKey : e.ctrlKey) ||
      e.altKey
    )
      return;
    if (platform === "windows" && e.isTrusted && !e.metaKey) {
      const zoom = zoomShortcut(e);
      if (zoom) {
        e.preventDefault();
        adjustZoom(zoom);
        return;
      }
    }
    if (e.key.toLowerCase() === "n" && e.shiftKey) {
      e.preventDefault();
      if (!e.repeat) void invoke("openNew");
    }
  });
  document.addEventListener("mousedown", (e) => {
    if (platform === "windows" || e.button !== 0 || !e.target.closest("[data-window-drag-region]"))
      return;
    if (e.detail === 2) void current.toggleMaximize();
    else sendNative("wails:drag");
  });
  const droppedPaths = new WeakMap();
  function prepareDrop(event, files) {
    const zone = event.currentTarget;
    const webview = native;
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
  // The Expo element is only an anchor. The actual guest is a sibling
  // WebView2 controller with no preload, host objects or web messages.
  const guests = new Map();
  let guestSequence = 0;
  let tail = Promise.resolve();
  function sendGuest(command, args) {
    const ordered = tail.then(() => invoke("guest." + command, args));
    tail = ordered.catch(() => {});
    return ordered;
  }
  function prepareGuest(element) {
    const id = ++guestSequence;
    const initialUrl = element.src || "about:blank";
    const state = { url: initialUrl, back: false, forward: false };
    const command = (name, args) => sendGuest(name, { ...args, webContentsId: id });
    const emit = (event, detail) => element.dispatchEvent(Object.assign(new Event(event), detail));
    const failure = (error) =>
      emit("did-fail-load", { errorDescription: error.message, errorCode: -2 });
    const entry = {
      command,
      state,
      emit,
      close: () => {
        if (!guests.delete(id)) return;
        return command("close").catch(failure);
      },
    };
    guests.set(id, entry);
    Object.assign(element, {
      getWebContentsId: () => id,
      getURL: () => state.url,
      canGoBack: () => state.back,
      canGoForward: () => state.forward,
      loadURL: async (url) => {
        await command("navigate", { url });
        entry.retryInitial = false;
      },
      goBack: () => command("back").catch(failure),
      goForward: () => command("forward").catch(failure),
      // A refused restore leaves the native controller on about:blank.
      // Refresh must ask for approval again through the normal navigation path.
      reload: () =>
        (entry.retryInitial ? element.loadURL(initialUrl) : command("reload")).catch(failure),
      stop: () => command("stop").catch(failure),
    });
    let previous;
    function layout() {
      if (!element.isConnected) {
        void entry.close();
        return;
      }
      if (!entry.started) {
        entry.started = true;
        emit("did-attach");
      }
      if (entry.ready) {
        const surface = element.parentElement;
        const r = surface.getBoundingClientRect();
        const px = (n) => Math.round(webkit ? n : n * window.devicePixelRatio);
        const visible =
          !document.hidden &&
          surface.style.pointerEvents === "auto" &&
          r.right > r.left &&
          r.bottom > r.top &&
          element.contains(
            document.elementFromPoint((r.left + r.right) / 2, (r.top + r.bottom) / 2),
          );
        const bounds = visible
          ? { left: px(r.left), top: px(r.top), right: px(r.right), bottom: px(r.bottom) }
          : {};
        const next = JSON.stringify(bounds);
        if (previous !== next) {
          previous = next;
          void command("bounds", bounds)
            .then(() => {
              if (visible && !entry.initialized) {
                entry.initialized = true;
                if (initialUrl !== "about:blank") {
                  entry.retryInitial = true;
                  return element.loadURL(initialUrl);
                }
              }
              return undefined;
            })
            .catch(failure);
        }
      }
      window.requestAnimationFrame(layout);
    }
    window.requestAnimationFrame(layout);
  }
  on("guest", ({ webContentsId, event, ...detail }) => {
    const entry = guests.get(webContentsId);
    if (!entry) return;
    if (event === "load-cancelled") return entry.emit("did-stop-loading", {});
    Object.assign(entry.state, detail);
    entry.emit(event, detail);
  });
  on("guest-shortcut", ({ webContentsId, action: shortcut }) => {
    const browserId = guests.get(webContentsId)?.browserId;
    if (!browserId) return;
    const newTab = shortcut === "new-tab";
    window.__byspaceReply({
      event: newTab ? "browser-new-tab-request" : "browser-shortcut",
      value: newTab
        ? { sourceBrowserId: browserId, url: "about:blank" }
        : { browserId, action: shortcut },
    });
  });
  const forBrowser = (browserId) => {
    const entry = [...guests.values()].find((v) => v.browserId === browserId && v.ready);
    if (!entry) throw new Error("Browser tab is unavailable");
    return entry;
  };
  const browser = {
    profilePartition: "persist:byspace-browser",
    listProfiles: action("browser.listProfiles"),
    createProfile: action("browser.createProfile"),
    renameProfile: action("browser.renameProfile"),
    removeProfile: action("browser.removeProfile"),
    clearProfile: action("browser.clearProfile"),
    prepareGuest,
    registerAttachedBrowser: async (input) => {
      const entry = guests.get(input.webContentsId);
      if (!entry) throw new Error("Browser closed");
      entry.browserId = input.browserId;
      await sendGuest("attach", input);
      entry.ready = true;
    },
    unregisterWorkspaceBrowser: async (id) => {
      await Promise.all(
        [...guests.values()]
          .filter((entry) => entry.browserId === id)
          .map((entry) => entry.close()),
      );
    },
    focus: async (id) => forBrowser(id).command("focus"),
    openDevTools: async (id) => forBrowser(id).command("devtools"),
    capturePage: async (id) => forBrowser(id).command("capture"),
    setWorkspaceActiveBrowser: (input) => sendGuest("active", input),
  };
  function askWithCheckbox(message, options) {
    return new Promise((resolve) => {
      const dialog = document.createElement("dialog");
      dialog.style.cssText =
        "max-width:min(28rem,80vw);overflow-wrap:anywhere;color-scheme:light dark";
      const heading = document.createElement("strong");
      heading.textContent = options.title;
      const text = document.createElement("p");
      text.textContent = message;
      const label = document.createElement("label");
      const check = document.createElement("input");
      check.type = "checkbox";
      check.checked = Boolean(options.checkboxChecked);
      label.append(check, options.checkboxLabel);
      const actions = document.createElement("div");
      actions.style.cssText = "display:flex;gap:8px;justify-content:flex-end;margin-top:1rem";
      for (const [choice, caption] of [
        ["internal", options.okLabel],
        ["external", options.cancelLabel],
      ]) {
        const button = document.createElement("button");
        button.textContent = caption;
        button.addEventListener("click", () => dialog.close(choice));
        actions.append(button);
      }
      dialog.append(heading, text, label, actions);
      dialog.addEventListener("close", () => {
        const dismissed = !dialog.returnValue;
        dialog.remove();
        resolve({
          confirmed: dialog.returnValue === "internal",
          dontAskAgain: !dismissed && check.checked,
          dismissed,
        });
      });
      document.body.append(dialog);
      dialog.showModal();
    });
  }
  window.paseoDesktop = {
    browser,
    webUtils: { prepareDrop, getPathForFile: (file) => droppedPaths.get(file) ?? "" },
    platform: webkit ? platform : "win32",
    windowChromeMode: { darwin: "native-mac", linux: "custom-linux" }[platform] ?? "native-windows",
    invoke,
    events: { on },
    window: { getCurrentWindow: () => current, openNew: action("openNew") },
    getPendingOpenProject: action("pendingProject"),
    agentNavigation: { ready: action("navigationReady") },
    dialog: {
      open: action("openDialog"),
      ask: (message, options) => invoke("ask", { ...options, message }),
      askWithCheckbox,
    },
    notification: {
      isSupported: async () => "Notification" in window,
      sendNotification: async (payload) => {
        if (!("Notification" in window)) return false;
        if (Notification.permission === "default") await Notification.requestPermission();
        if (Notification.permission !== "granted") return false;
        const { title, body, data } = typeof payload === "string" ? { title: payload } : payload;
        const settings = await invoke("get_desktop_settings");
        const notification = new Notification(title, {
          body,
          data,
          silent: !settings.notifications.playSound,
        });
        notification.addEventListener(
          "click",
          async (event) => {
            if (platform === "windows") {
              if (!event.isTrusted) return;
              try {
                const win = await currentWindow();
                if (await win.IsMinimised()) await win.UnMinimise();
                await win.Focus();
              } catch {
                window.focus();
              }
            } else {
              window.focus();
            }
            const target = notification.data;
            if (target && typeof target === "object" && Object.keys(target).length) {
              window.__byspaceReply({
                event: "notification-click",
                value: { data: target },
              });
            }
          },
          { once: true },
        );
        if (platform !== "windows") return true;
        // WebView2 may reject a notification after its constructor returns.
        // A successful handoff still says nothing about a user clicking it.
        const waitForDelivery = (resolve) => {
          let settled = false;
          const timeout = setTimeout(() => finish(false), 5000);
          const finish = (shown) => {
            if (settled) return;
            settled = true;
            clearTimeout(timeout);
            resolve(shown);
          };
          notification.addEventListener("show", () => finish(true), { once: true });
          notification.addEventListener("error", () => finish(false), { once: true });
          notification.addEventListener("close", () => finish(false), { once: true });
        };
        return new Promise(waitForDelivery);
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
        if (platform === "windows") await invoke("setCapturingShortcut", { enabled: capturing });
      },
    },
  };
})();
