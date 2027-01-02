// node internal/web/smoke.mjs <built-byspace> <evidence-dir> [chromium-path]
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const [, , program, output, executablePath] = process.argv;
assert(program && output, "Specify a BySpace executable and evidence directory");
const sandbox = await mkdtemp(path.join(os.tmpdir(), "byspace-smoke-"));
const home = path.join(sandbox, "data");
await mkdir(output, { recursive: true });
const records = [];
function invoke(...args) {
  const result = JSON.parse(
    execFileSync(path.resolve(program), ["--json", "--home", home, ...args], {
      cwd: sandbox,
      env: {
        PATH: sandbox,
        HOME: sandbox,
        USERPROFILE: sandbox,
        TMP: sandbox,
        TEMP: sandbox,
        TMPDIR: sandbox,
      },
      encoding: "utf8",
      timeout: 30000,
    }),
  );
  records.push({ args, result });
  return result;
}
let browser;
try {
  const started = invoke("onboard", "--listen", "127.0.0.1:0", "--voice", "disable", "--no-relay");
  let origin = "http://" + started.listen;
  browser = await chromium.launch({
    executablePath,
    args: [
      "--disable-background-networking",
      "--disable-component-update",
      "--no-first-run",
      "--host-resolver-rules=MAP localhost 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
      "--proxy-server=http://127.0.0.1:9",
    ],
  });
  const context = await browser.newContext({
    viewport: { width: 1280, height: 800 },
    locale: "en-US",
    serviceWorkers: "block",
  });
  let blocked = 0;
  let attempts = 0;
  await context.route("**/*", (route) => {
    if (new URL(route.request().url()).origin === origin) return route.continue();
    blocked++;
    return route.abort();
  });
  await context.routeWebSocket(/.*/, (socket) => {
    if (new URL(socket.url()).origin === origin.replace("http:", "ws:")) {
      attempts++;
      return void socket.connectToServer();
    }
    blocked++;
    return socket.close();
  });
  const page = await context.newPage();
  assert.equal((await page.goto(origin)).status(), 404);
  await page.screenshot({ path: path.join(output, "disabled.png") });
  invoke("daemon", "config", "set", "features.webUi.enabled", "true");
  const replacement = invoke("daemon", "restart");
  assert.equal(replacement.supervisorPid, started.pid);
  origin = "http://" + replacement.listen.replace("127.0.0.1", "localhost");
  page.setDefaultTimeout(15000);
  async function record(name, status) {
    await page.screenshot({ path: path.join(output, name + ".png") });
    records.push({
      name,
      status,
      title: await page.title(),
      text: (await page.locator("body").innerText()).slice(0, 500),
      attempts,
      blocked,
    });
  }
  for (const [name, target] of [
    ["enabled", "/"],
    ["deep-link", "/h/example/agent/123"],
    ["refresh", null],
  ]) {
    const response = target ? await page.goto(origin + target) : await page.reload();
    assert.equal(response.status(), 200);
    const direct = page.getByTestId("welcome-direct-connection");
    try {
      await direct.waitFor();
    } finally {
      await record(name, response.status());
    }
    if (name === "enabled") {
      assert(attempts > 0, "The Expo client must try the embedded Daemon");
      const before = attempts;
      await direct.click();
      await page.getByTestId("direct-host-input").fill(new URL(origin).hostname);
      await page.getByTestId("direct-port-input").fill(new URL(origin).port);
      const ssl = page.getByRole("checkbox", { name: "Use SSL", exact: true });
      if (await ssl.isChecked()) await ssl.press("Space");
      await page.getByTestId("direct-host-submit").click();
      try {
        await page
          .getByText(/Invite required|Only invited accounts/i)
          .first()
          .waitFor();
        assert(attempts > before, "The direct form must contact the embedded Daemon");
      } finally {
        await record("authorization", response.status());
      }
    }
  }
  records.push({ blocked });
  assert.equal(blocked, 0, "The embedded client attempted an unexpected network request");
} finally {
  await browser?.close();
  invoke("daemon", "stop");
  await writeFile(
    path.join(output, "web.json"),
    JSON.stringify(records, null, 2).replaceAll(
      JSON.stringify(sandbox).slice(1, -1),
      "<test-root>",
    ),
  );
  // On Windows the supervisor can still hold daemon.log just after stop.
  await rm(sandbox, { recursive: true, force: true, maxRetries: 10, retryDelay: 150 });
}
