// Linux integration check: node internal/web/journey.mjs <packed-byspace> [screenshots]
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { setTimeout as wait } from "node:timers/promises";
import { createBySpaceApi, createMemoryDeviceKeyStore } from "@byspace/client";
import { DaemonClient } from "@byspace/client/internal/daemon-client";

const [, , program, screenshots] = process.argv;
assert(program && process.platform === "linux", "Pass a Linux executable");
const home = fs.mkdtempSync(path.join(os.tmpdir(), "byspace-journey-"));
const cwd = path.join(home, "project");
const bin = path.join(home, "bin");
const env = {
  HOME: home,
  TMPDIR: home,
  PATH: bin,
  GIT_CONFIG_NOSYSTEM: "1",
  GIT_CONFIG_GLOBAL: "/dev/null",
  GIT_ALLOW_PROTOCOL: "",
};
const cli = (...args) =>
  JSON.parse(
    execFileSync(path.resolve(program), ["--json", "--home", path.join(home, "data"), ...args], {
      cwd: home,
      env,
      timeout: 60000,
    }),
  );
const metrics = {};
const clients = new Set();
let origin, terminal, browser, started;
async function eventually(check) {
  const deadline = performance.now() + 15000;
  while (performance.now() < deadline) {
    const result = await check();
    if (result) return result;
    await wait(50);
  }
  throw Error("Timed out: " + String(check));
}
async function connect(name, keys = createMemoryDeviceKeyStore(), first = true) {
  const client = new DaemonClient({
    url: origin.replace("http:", "ws:") + "/ws",
    clientId: name,
    deviceKeyStore: keys,
    ...(first ? { invite: cli("access", "invite", "--add-device", "owner").token } : {}),
    connectTimeoutMs: 15000,
    reconnect: { enabled: false },
  });
  clients.add(client);
  await client.connect();
  return { client, api: createBySpaceApi(client) };
}
async function disconnect() {
  for (const client of clients) await client.close();
  clients.clear();
}
async function submitInBrowser() {
  const { chromium } = await import("playwright");
  fs.mkdirSync(screenshots, { recursive: true });
  browser = await chromium.launch({
    executablePath: process.env.CHROMIUM,
    args: [
      "--disable-background-networking",
      "--disable-component-update",
      "--disable-sync",
      "--no-first-run",
      "--host-resolver-rules=MAP localhost 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
    ],
  });
  const ctx = await browser.newContext({
    locale: "en-US",
    viewport: { width: 1280, height: 900 },
    hasTouch: true,
    serviceWorkers: "block",
    reducedMotion: "reduce",
  });
  let blocked = 0;
  await ctx.route("**/*", (route) => {
    if (new URL(route.request().url()).origin === origin) return route.continue();
    blocked++;
    return route.abort();
  });
  await ctx.routeWebSocket("**/*", (socket) => {
    if (socket.url() === origin.replace("http:", "ws:") + "/ws") {
      socket.connectToServer();
      return;
    }
    blocked++;
    return socket.close();
  });
  const p = await ctx.newPage();
  p.setDefaultTimeout(45000);
  const shot = (name) =>
    p.screenshot({
      path: path.join(screenshots, name + ".png"),
      mask: [p.getByTestId("direct-host-uri-input")],
    });
  const click = (id) => p.getByTestId(id).filter({ visible: true }).first().click();
  await p.goto(origin, { waitUntil: "domcontentloaded" });
  await click("welcome-direct-connection");
  await click("direct-mode-uri");
  await p
    .getByTestId("direct-host-uri-input")
    .fill(cli("access", "invite", "--add-device", "owner").links.local);
  await click("direct-host-submit");
  await p.getByTestId("sidebar-add-project").waitFor();
  const skip = p.getByRole("button", { name: "Skip setup", exact: true });
  if (await skip.isVisible()) await skip.click();
  const row = p
    .locator('[data-testid^="sidebar-workspace-row-"]')
    .filter({ hasText: "Review" })
    .first();
  await row.waitFor();
  if (await skip.isVisible()) await skip.click();
  await row.click();
  await click("workspace-new-tab-agent");
  const select = p.getByText("Select model", { exact: true }).first();
  await select.click();
  await p
    .getByText(/Isolated/i)
    .first()
    .click();
  await p.locator("[contenteditable=true],textarea").filter({ visible: true }).first().click();
  await p.keyboard.insertText("wait for approval");
  await p
    .getByRole("button", { name: /^(Send|Create agent|Start agent)/i })
    .filter({ visible: true })
    .last()
    .tap();
  await p.getByText("fixture", { exact: false }).first().waitFor();
  await shot("pending");
  return async () => {
    const denied = p.getByText("Denied", { exact: true }).first();
    await denied.waitFor();
    await shot("declined");
    await p.setViewportSize({ width: 390, height: 844 });
    await p.reload();
    await denied.waitFor();
    await shot("reloaded");
    metrics.blockedBrowserRequests = blocked;
    assert.equal(blocked, 0);
    await browser.close();
    browser = undefined;
  };
}

function memory() {
  const { pid, workerPid } = cli("status");
  const rss = (id) =>
    Number(fs.readFileSync("/proc/" + id + "/status", "utf8").match(/VmRSS:\s+(\d+)/)[1]);
  return { supervisor: rss(pid), worker: rss(workerPid) };
}
async function attach(handle, receive = () => {}) {
  let replayed = false;
  const subscription = handle.subscribe((e) => {
    if (e.type === "output") receive(Buffer.from(e.data).toString());
    if (e.type === "replay" && e.replay.type === "end") replayed = true;
  });
  await subscription.ready;
  await eventually(() => replayed);
  return subscription;
}
try {
  fs.mkdirSync(bin);
  fs.mkdirSync(cwd);
  fs.symlinkSync("/usr/bin/git", path.join(bin, "git"));
  execFileSync("go", ["build", "-o", path.join(bin, "codex"), "./cmd/byspace/testdata/codex"]);
  const git = (...args) =>
    execFileSync(
      "/usr/bin/git",
      [
        "-c",
        "user.name=Sample",
        "-c",
        "user.email=test@example.invalid",
        "-c",
        "core.hooksPath=/dev/null",
        ...args,
      ],
      { cwd, env },
    );
  git("init", "--template=", "-b", "trunk");
  const file = "brief.txt";
  fs.writeFileSync(path.join(cwd, file), "Original");
  git("add", file);
  git("commit", "-m", "Initial");
  cli("config", "set", "daemon.listen", "127.0.0.1:0");
  cli("config", "set", "features.webUi.enabled", "true");
  const start = performance.now();
  started = cli("start");
  const endpoint = () => "http://" + started.listen.replace("127.0.0.1", "localhost");
  origin = endpoint();
  const landing = await fetch(origin, { redirect: "error" });
  assert.equal(landing.status, 200);
  assert.match(await landing.text(), /\/_expo\/static\//);
  metrics.startToHTMLms = performance.now() - start;
  metrics.idleKiB = memory();
  const keys = createMemoryDeviceKeyStore();
  const a = await connect("first");
  let b = await connect("second", keys);
  const w = await a.api.workspaces.create({
    source: { kind: "directory", path: cwd },
    title: "Review",
  });
  const checkWeb = screenshots ? await submitInBrowser() : null;
  const agent = checkWeb
    ? a.api.agents.ref((await a.api.agents.list()).entries[0].agent.id)
    : await a.api.workspaces.ref(w.id).agents.create({
        config: { provider: "codex/isolated", modeId: "read-only" },
        prompt: "wait for approval",
        clientMessageId: "fixture",
        idempotencyKey: "first",
      });
  const remote = b.api.agents.ref(agent.id);
  const request = await eventually(async () => {
    await remote.refresh();
    return remote.pendingPermissions[0];
  });
  await remote.respondToPermission({
    requestId: request.id,
    response: { behavior: "deny" },
    wait: true,
    timeoutMs: 5000,
  });
  const history = async (handle) =>
    (await handle.timeline.refetch({ direction: "tail" })).entries.map((x) => x.item);
  const hasDenial = async (handle) =>
    (await history(handle))
      .filter((x) => x.type === "assistant_message")
      .map((x) => x.text)
      .join("") === "Denied";
  await eventually(() => hasDenial(agent));
  await checkWeb?.();
  console.log("Second device declined, first received Denied");
  const before = await b.client.readFile(cwd, file);
  const save = {
    cwd,
    path: file,
    expectedRevision: before.revision,
    expectedModifiedAt: before.modifiedAt,
    content: "Reviewed",
  };
  await a.client.writeFile(save);
  assert.equal((await b.client.writeFile({ ...save, content: "stale" })).status, "conflict");
  const gitTimes = [];
  for (let i = 0; i < 10; i++) {
    const t = performance.now();
    const diff = await b.client.readDiff({
      cwd,
      base: { kind: "rev", rev: "HEAD" },
      head: { kind: "worktree" },
    });
    assert.equal(diff.files[0].hunks[0].lines.at(-1).content, "Reviewed");
    gitTimes.push(performance.now() - t);
  }
  metrics.diffms = gitTimes;
  console.log("Stale write rejected and diff verified");
  terminal = await a.api.terminals.create({
    workspaceId: w.id,
    command: "/bin/sh",
    args: [
      "-c",
      "/bin/stty -echo; echo READY; i=0; while read x; do i=$((i+1)); echo ACK-$i; done",
    ],
  });
  const visible = async (handle, text) =>
    (await handle.capture()).lines.some((line) => line.trim() === text);
  await eventually(() => visible(terminal, "READY"));
  const observer = b.api.terminals.ref(terminal.id);
  const writer = await attach(terminal);
  let output = "";
  const viewer = await attach(observer, (text) => (output += text));
  metrics.activeKiB = memory();
  metrics.terminalEchoMs = [];
  for (let i = 1; i <= 20; i++) {
    const t = performance.now();
    terminal.sendKeys(["Enter"]);
    while (!output.includes("ACK-" + i + "\r")) {
      await wait(1);
      assert(performance.now() - t < 5000, JSON.stringify(output));
    }
    metrics.terminalEchoMs.push(performance.now() - t);
  }
  writer();
  viewer();
  await disconnect();
  const restart = performance.now();
  started = cli("restart");
  origin = endpoint();
  b = await connect("second", keys, false);
  const restored = b.api.agents.ref(agent.id);
  assert(await hasDenial(restored));
  metrics.restartAndHistoryMs = performance.now() - restart;
  const resumed = b.api.terminals.ref(terminal.id);
  await eventually(() => visible(resumed, "ACK-20"));
  const replay = await attach(resumed);
  resumed.sendKeys(["Enter"]);
  await eventually(() => visible(resumed, "ACK-21"));
  replay();
  const finished = terminal.id;
  terminal = null;
  assert.equal(cli("terminal", "kill", finished).success, true);
  console.log("Daemon restarted, second login, history and PTY state recovered");
  const long = performance.now();
  await restored.send("long", { messageId: "continue" });
  assert.equal((await restored.waitForFinish(20000)).status, "idle");
  const entries = [];
  for await (const page of restored.timeline.pages({ limit: 200 })) {
    assert(page.entries.length <= 200);
    entries.unshift(...page.entries);
    assert(entries.length <= 210);
  }
  assert.equal(new Set(entries.map((entry) => entry.seqStart)).size, entries.length);
  assert.equal(
    entries.filter((x) => x.item.type === "assistant_message" && x.item.text === "Text").length,
    205,
  );
  metrics.historyEntries = entries.length;
  metrics.resumeToTimelineMs = performance.now() - long;
  await b.api.workspaces.archive(w.id);
  await eventually(async () =>
    (await b.api.workspaces.listArchived()).workspaces.some((row) => row.workspaceId === w.id),
  );
  await b.api.workspaces.ref(w.id).restore();
  await eventually(async () =>
    (await b.api.workspaces.list()).entries.some((row) => row.id === w.id),
  );
  assert.equal(fs.readFileSync(path.join(cwd, file), "utf8"), "Reviewed");
  console.log("Continued conversation, archived and restored workspace with edits");
  console.log(JSON.stringify(metrics));
} finally {
  try {
    await Promise.allSettled([browser?.close(), disconnect()]);
    if (terminal) cli("terminal", "kill", terminal.id);
  } finally {
    if (started) cli("stop");
    fs.rmSync(home, { recursive: true, force: true });
  }
}
