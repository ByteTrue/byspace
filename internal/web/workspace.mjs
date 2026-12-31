// Run after build:headless. Only the checkout's Go binary serves this browser.
import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium, expect } from "@playwright/test";

const win = process.platform === "win32";
const exe = fileURLToPath(new URL("../../build/byspace" + (win ? ".exe" : ""), import.meta.url));
assert.match(
  execFileSync("go", ["version", "-m", exe], { encoding: "utf8" }),
  /path\s+github.com\/ByteTrue\/byspace\/cmd\/byspace/,
);
const git = execFileSync(win ? "where.exe" : "which", ["git"], { encoding: "utf8" }).split(
  /\r?\n/,
)[0];
const sandbox = mkdtempSync(path.join(tmpdir(), "byspace-ui-"));
const bin = path.join(sandbox, "bin");
const root = path.join(sandbox, "ExampleProject");
const home = path.join(sandbox, "data");
const source = path.join(root, "audit.ts");
const env = {
  SystemRoot: process.env.SystemRoot,
  WINDIR: process.env.WINDIR,
  COMSPEC: process.env.COMSPEC,
  HOME: sandbox,
  USERPROFILE: sandbox,
  APPDATA: sandbox,
  LOCALAPPDATA: sandbox,
  TEMP: sandbox,
  TMP: sandbox,
  TMPDIR: sandbox,
  PATH: [
    bin,
    path.dirname(git),
    ...(win ? [path.join(process.env.SystemRoot, "System32")] : []),
  ].join(path.delimiter),
  GIT_CONFIG_NOSYSTEM: "1",
  GIT_CONFIG_GLOBAL: path.join(sandbox, "empty"),
  GIT_ALLOW_PROTOCOL: "",
};
const run = (program, ...args) =>
  execFileSync(program, args, {
    env,
    cwd: root,
    timeout: 30000,
    windowsHide: true,
    stdio: "pipe",
    encoding: "utf8",
  });
const cli = (...args) => JSON.parse(run(exe, "--json", "--home", home, ...args));
let browser, started;
try {
  mkdirSync(root);
  mkdirSync(bin);
  // Only a local transcript is imported. No installed Pi profile is needed.
  execFileSync(
    "go",
    ["build", "-o", path.join(bin, win ? "pi.exe" : "pi"), "./cmd/byspace/testdata/acp"],
    {
      cwd: fileURLToPath(new URL("../../", import.meta.url)),
    },
  );
  writeFileSync(env.GIT_CONFIG_GLOBAL, "");
  writeFileSync(source, "const before = true;\n");
  run(git, "init", "-b", "main");
  run(git, "add", "audit.ts");
  run(
    git,
    "-c",
    "user.name=Fixture",
    "-c",
    "user.email=test@example.invalid",
    "commit",
    "-m",
    "fixture",
  );
  started = cli(
    "onboard",
    "--listen",
    "127.0.0.1:0",
    "--voice",
    "disable",
    "--no-relay",
    "--no-mcp",
  );
  cli("daemon", "config", "set", "features.webUi.enabled", "true");
  const { listen } = cli("daemon", "restart");
  assert.match(listen, /^127\.0\.0\.1:\d+$/);
  const origin = "http://" + listen.replace("127.0.0.1", "localhost");
  browser = await chromium.launch({
    executablePath: process.argv[2],
    args: ["--disable-background-networking", "--disable-sync", "--disable-component-update"],
  });
  const ctx = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    locale: "en-US",
    serviceWorkers: "block",
    reducedMotion: "reduce",
  });
  await ctx.route("**/*", (r) =>
    new URL(r.request().url()).origin === origin ? r.continue() : r.abort(),
  );
  await ctx.routeWebSocket("**/*", (s) =>
    new URL(s.url()).origin === origin.replace("http:", "ws:") ? s.connectToServer() : s.close(),
  );
  const page = await ctx.newPage();
  page.setDefaultTimeout(25000);
  const ui = (id) => page.getByTestId(id).filter({ visible: true }).first();
  const click = (id) => ui(id).click();
  await page.goto(origin);
  await click("welcome-direct-connection");
  await click("direct-mode-uri");
  await ui("direct-host-uri-input").fill(
    cli("access", "invite", "--add-device", "owner", "--expires", "5m").links.local,
  );
  await click("direct-host-submit");
  await page.getByRole("button", { name: "Skip setup", exact: true }).click();
  await click("sidebar-add-project");
  await ui("add-project-flow-input").fill(root);
  await click("add-project-flow-submit");
  await page.getByText("ExampleProject", { exact: true }).first().waitFor();
  for (const id of [
    "sidebar-global-new-workspace",
    "workspace-create-isolation-trigger",
    "workspace-create-isolation-local",
    "new-workspace-launch-trigger",
    "new-workspace-launch-option-blank",
    "new-workspace-launch-submit",
  ])
    await click(id);
  const toggle = ui("workspace-explorer-toggle");
  await toggle.waitFor();
  const { entries } = cli("workspace", "ls");
  assert.equal(entries.length, 1);
  assert.equal(path.resolve(entries[0].workspaceDirectory), root);
  assert.deepEqual(cli("worktree", "ls", "--cwd", root).worktrees, []);
  const providers = cli("provider", "ls").entries;
  assert.equal(providers.find((p) => p.provider === "codex").status, "unavailable");
  assert.throws(() => cli("provider", "models", "codex"), /Codex CLI not found/);
  if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
  const tab = async (id) => {
    const item = ui("workspace-explorer-sidebar").getByTestId("workspace-tab-" + id);
    if ((await item.getAttribute("aria-selected")) !== "true")
      await item.click({ position: { x: 12, y: 13 } });
  };
  await tab("files");
  await ui("file-explorer-tree-scroll").getByText("audit.ts", { exact: true }).first().click();
  const editor = ui("file-source-editor").locator(".cm-content").first();
  await expect(editor).toContainText("const before");
  await editor.fill("const after = true;\n");
  await expect
    .poll(() => readFileSync(source, "utf8"), { timeout: 10000 })
    .toContain("const after");
  assert.match(run(git, "diff", "--", "audit.ts"), /\+const after/);
  await tab("changes_tree");
  await page
    .locator('[data-testid^="diff-tree-file-"][data-testid$="-toggle"]')
    .filter({ visible: true })
    .first()
    .click();
  await ui("working-diff-panel").waitFor();
  await expect(ui("changes-tree-panel")).toContainText("audit.ts");
  const sessions = path.join(home, "pi", ".pi", "agent", "sessions", "fixture");
  mkdirSync(sessions, { recursive: true });
  const transcript = [
    { type: "session", id: randomUUID(), cwd: root, version: 3 },
    {
      type: "message",
      id: "u1",
      parentId: null,
      message: { role: "user", content: "Synthetic import request" },
    },
    {
      type: "message",
      id: "a1",
      parentId: "u1",
      message: { role: "assistant", content: [{ type: "text", text: "Synthetic import reply" }] },
    },
  ];
  writeFileSync(
    path.join(sessions, "fixture.jsonl"),
    transcript.map((row) => JSON.stringify(row)).join("\n") + "\n",
  );
  await page.getByRole("button", { name: "Workspace actions" }).click();
  await click("workspace-header-import-agent");
  await ui("import-session-sheet")
    .getByText("Synthetic import request", { exact: false })
    .first()
    .click();
  await page.getByText("Synthetic import reply", { exact: false }).first().waitFor();
  const imported = cli("agent", "ls").entries;
  assert.equal(imported.length, 1);
  assert.equal(imported[0].agent.workspaceId, entries[0].id);
  assert.equal(imported[0].agent.provider, "pi");
  assert.equal(cli("workspace", "ls").entries.length, 1);
  await page.goto(origin + "/settings/general");
  await ui("settings-sidebar").waitFor();
  if (!(await ui("settings-host-section-tools").isVisible()))
    await click("settings-host-" + readFileSync(path.join(home, "server-id"), "utf8").trim());
  await click("settings-host-section-tools");
  const prompt = "host-page-append-system-prompt-";
  await click(prompt + "edit");
  await ui(prompt + "input").fill("Saved message");
  await click(prompt + "save");
  await ui(prompt + "sheet").waitFor({ state: "hidden" });
  await page.reload();
  await click(prompt + "edit");
  await expect(ui(prompt + "input")).toHaveValue("Saved message");
  await ui(prompt + "input").fill("Unsaved");
  await click(prompt + "reset");
  await expect(ui(prompt + "input")).toHaveValue("Saved message");
  await expect(ui(prompt + "save")).toBeDisabled();
  console.log("PASS Go workspace, file autosave, Git changes, synthetic history and prompt reset");
} finally {
  await browser?.close();
  if (started) cli("daemon", "stop");
  rmSync(sandbox, { recursive: true, force: true, maxRetries: 10, retryDelay: 150 });
}
