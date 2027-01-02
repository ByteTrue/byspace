// Run after build:headless. Only the checkout's Go binary serves this browser.
import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readdirSync, mkdirSync, writeFileSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium, expect } from "@playwright/test";

const win = process.platform === "win32";
const exe = fileURLToPath(new URL("../../build/byspace" + (win ? ".exe" : ""), import.meta.url));
const buildInfo = execFileSync("go", ["version", "-m", exe], { encoding: "utf8" });
assert.match(buildInfo, /path\s+github.com\/ByteTrue\/byspace\/cmd\/byspace/);
const git = execFileSync(win ? "where.exe" : "which", ["git"], { encoding: "utf8" }).split(
  /\r?\n/,
)[0];
// Keep the eight required browser jobs independent. Local runs reuse one fixture per workspace type.
const groups = [
  ["plain", "files"],
  ["plain", "menu"],
  ["plain", "workspace"],
  ["plain", "project"],
  ["git", "changes"],
  ["git", "import"],
  ["git", "settings"],
  ["worktree", "worktree"],
];
const projectRemoval = process.argv.includes("--project-removal");
const paginationOnly = process.argv.includes("--archive-pages");
const preferencesOnly = process.argv.includes("--preferences");
const compactOnly = process.argv.includes("--compact");
const providerPreferences = process.argv.includes("--provider-preferences");
const noQuota = providerPreferences && process.argv.includes("--no-quota");
const usageOnly = providerPreferences || process.argv.slice(2).includes("--catalog-usage");
const shard = process.env.PLAYWRIGHT_SHARD;
if (shard !== undefined && !/^[1-8]\/8$/.test(shard))
  throw new Error("Expected PLAYWRIGHT_SHARD 1/8 through 8/8");
const selected = paginationOnly ? groups[2] : shard && groups[Number(shard[0]) - 1];
const covers = (name) => !projectRemoval && (!selected || selected[1] === name);
const scenarios = selected ? [selected[0]] : ["git", "plain", "worktree"];
if (covers("settings")) scenarios.push("usage");
function stopFixture(cli) {
  // Terminal workers survive a daemon stop and hold their cwd open on Windows.
  try {
    for (const terminal of cli("terminal", "ls", "--all").terminals) {
      cli("terminal", "kill", terminal.id);
    }
  } finally {
    cli("daemon", "stop");
  }
}

function selectedScenarios() {
  if (compactOnly) return ["plain"];
  if (preferencesOnly) return ["git"];
  if (usageOnly) return ["usage"];
  return scenarios;
}

for (const scenario of selectedScenarios()) {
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
  const cli = (...args) => {
    // Fixture assertions need the original first-page descriptors, including labels.
    const raw = ["workspace", "project"].includes(args[0]) && args[1] === "ls";
    return JSON.parse(run(exe, raw ? "--raw-json" : "--json", "--home", home, ...args));
  };
  let browser, started;
  try {
    mkdirSync(root);
    mkdirSync(bin);
    // Resolve model and usage reads only against checkout-built fixtures.
    const noTools =
      compactOnly ||
      preferencesOnly ||
      noQuota ||
      projectRemoval ||
      process.argv.includes("--empty-import") ||
      process.argv.includes("--static-pi");
    let tools = [];
    if (scenario === "usage" && !noQuota)
      tools = [
        ["codex", "usage"],
        ["opencode", "acp"],
      ];
    else if (!noTools) tools = [["pi", "acp"]];
    for (const [name, fixture] of tools) {
      execFileSync(
        "go",
        [
          "build",
          "-o",
          path.join(bin, name + (win ? ".exe" : "")),
          "./cmd/byspace/testdata/" + fixture,
        ],
        { cwd: fileURLToPath(new URL("../../", import.meta.url)) },
      );
    }
    writeFileSync(env.GIT_CONFIG_GLOBAL, "");
    writeFileSync(source, "const before = true;\n");
    if (scenario === "git" || scenario === "worktree") {
      writeFileSync(path.join(root, "second.txt"), "before\n");
      run(git, "init", "-b", "main");
      run(git, "add", "audit.ts", "second.txt");
      if (scenario === "git" && covers("changes")) {
        const { seedSearch } = await import("./file-review.mjs");
        seedSearch(root);
        run(git, "add", ".gitignore", "z docs/needle.md");
      }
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
      if (scenario === "git" && covers("changes")) {
        run(git, "config", "--local", "user.name", "Fixture");
        run(git, "config", "--local", "user.email", "fixture@example.invalid");
        run(git, "switch", "-c", "review-topic");
      }
    }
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
    if (providerPreferences && !noQuota) {
      writeFileSync(path.join(home, "fixture-usage-count"), "");
      if (win) {
        // Inert fixture, not a runnable provider. Only Windows install metadata is inspected.
        writeFileSync(path.join(bin, "pi.cmd"), "");
        const pkg = path.join(bin, "node_modules", "@earendil-works", "pi-coding-agent");
        mkdirSync(pkg, { recursive: true });
        writeFileSync(
          path.join(pkg, "package.json"),
          JSON.stringify({
            name: "@earendil-works/pi-coding-agent",
            version: "1.23.45-fixture",
          }),
        );
      }
    }
    if (scenario === "usage" && !noQuota)
      cli(
        "daemon",
        "config",
        "set",
        "daemon.usage.sources",
        JSON.stringify(["codex", "openrouter-host"]),
      );
    const { listen } = cli("daemon", "restart");
    assert.match(listen, /^127\.0\.0\.1:\d+$/);
    const origin = "http://" + listen.replace("127.0.0.1", "localhost");
    browser = await chromium.launch({
      executablePath: process.argv[2]?.startsWith("--") ? undefined : process.argv[2],
      args: ["--disable-background-networking", "--disable-sync", "--disable-component-update"],
    });
    const ctx = await browser.newContext({
      viewport: compactOnly ? { width: 390, height: 844 } : { width: 1440, height: 900 },
      hasTouch: compactOnly,
      locale: "en-US",
      serviceWorkers: "block",
      reducedMotion: "reduce",
    });
    await ctx.route("**/*", (r) =>
      new URL(r.request().url()).origin === origin ? r.continue() : r.abort(),
    );
    // Optional timing fixture. Only delay archive/undo within this disposable host.
    const pagination = paginationOnly ? await import("./archive-pages.mjs") : null;
    const feedback = scenario === "plain" && process.argv.includes("--archive-feedback");
    let hold, release;
    let missing = false;
    const forwardHeldRequest = async () => {
      await expect.poll(() => typeof release).toBe("function");
      const send = release;
      release = undefined;
      send();
    };
    await ctx.routeWebSocket("**/*", (s) => {
      if (new URL(s.url()).origin !== origin.replace("http:", "ws:")) return s.close();
      const remote = s.connectToServer();
      if (pagination) pagination.observe(s, remote);
      if (!feedback) return;
      s.onMessage((data) => {
        if (typeof data === "string" && hold && data.includes(hold)) {
          const frame = JSON.parse(data);
          if (frame.message?.type === hold) {
            hold = null;
            // Exercise the real Go refusal for a nonexistent synthetic ID.
            if (missing) frame.message.workspaceId = "wks_missing_fixture";
            release = () => remote.send(JSON.stringify(frame));
            return;
          }
        }
        remote.send(data);
      });
    });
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
    if (compactOnly) {
      const { checkCompact } = await import("./compact.mjs");
      await checkCompact({ page, cli, root });
      continue;
    }
    if (providerPreferences) {
      const { checkPreferences } = await import("./provider-preferences.mjs");
      await checkPreferences({ page, origin, home, ui, click, cli, noQuota, win });
      continue;
    }
    if (scenario === "usage") {
      // Only the fixture CLIs in this temporary PATH are visible to the host.
      const reports = cli("usage", "ls");
      const quota = reports.find((r) => r.sourceId === "codex");
      assert.equal(quota.report.status, "available");
      assert.equal(quota.report.windows.length, 4);
      assert.equal(quota.report.windows[0].durationSeconds, 18000);
      assert.equal(quota.report.windows[0].resetsAt, "2031-01-01T00:00:00Z");
      assert.equal(quota.report.balances[0].unit, "credits");
      assert.equal(quota.report.balances[0].remaining, 1234);
      assert.equal(
        reports.find((r) => r.sourceId === "openrouter-host").report.status,
        "unavailable",
      );
      assert.deepEqual(
        cli("provider", "models", "codex").models.map((m) => m.id),
        ["catalog-visible"],
      );
      await page.goto(origin + "/settings/general");
      await ui("settings-sidebar").waitFor();
      if (!(await ui("settings-host-section-usage").isVisible()))
        await click("settings-host-" + readFileSync(path.join(home, "server-id"), "utf8").trim());
      await click("settings-host-section-usage");
      const card = ui("usage-report-" + quota.id);
      for (const text of [
        "5-hour",
        "42% used",
        "Weekly",
        "74% used",
        "Individual spend limit",
        "33% used",
        "19% used",
        "1,234 left",
      ]) {
        await expect(card.getByText(text, { exact: true })).toBeVisible();
      }
      await expect(card).toContainText("resets in");
      await expect(ui("usage-card")).toContainText(
        "No usage authorization configured. Set BYSPACE_USAGE_OPENROUTER_HOST_TOKEN on the host and restart.",
      );
      const fetched = () => cli("usage", "inspect", quota.id).fetchedAt;
      const before = fetched();
      await card.getByTestId("usage-refresh").click();
      await expect.poll(fetched).not.toBe(before);
      await click("usage-options-menu");
      await click("usage-display-remaining");
      await expect(ui("usage-display-remaining")).toHaveAttribute("aria-selected", "true");
      await page.mouse.click(0, 0);
      await expect(card).toContainText("58% left");
      await page.reload();
      await expect(card).toContainText("58% left", { timeout: 15000 });
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(card).toContainText("67% left");
      await expect
        .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
        .toBeLessThanOrEqual(390);
      await page.setViewportSize({ width: 1440, height: 900 });
      writeFileSync(path.join(home, "fixture-signed-out"), "");
      await card.getByTestId("usage-refresh").click();
      await expect(ui("usage-card")).toContainText(
        "Not signed in to Codex. Run byspace provider login codex on this host.",
      );
      await expect(ui("usage-card")).not.toContainText("1,234");
      console.log("PASS synthetic signed-out profile with no stale balance");
      console.log(
        "PASS synthetic Codex usage, named and spend windows, credits, reset, forced refresh and saved remaining mode",
      );
      await click("settings-host-section-providers");
      await expect(ui("provider-row-claude")).toContainText("Not installed");
      await click("provider-row-opencode");
      await click("provider-refresh");
      await expect(ui("provider-shown-model-opencode/fixture-free")).toContainText(
        "Fixture Flash Free",
        { timeout: 15000 },
      );
      assert.deepEqual(
        cli("provider", "models", "opencode").models.map((m) => m.id),
        ["demo/fast", "opencode/fixture-free"],
      );
      console.log(
        "PASS synthetic connected and API catalog, excluded disconnected and hidden models",
      );
      await page.goto(origin);
      await click("sidebar-add-project");
      await ui("add-project-flow-input").fill(root);
      await click("add-project-flow-submit");
      await click("sidebar-global-new-workspace");
      await click("combined-model-selector");
      await ui("model-search-input").fill("Fixture Flash");
      await expect(
        ui("combobox-desktop-container").getByText("Fixture Flash Free", { exact: true }),
      ).toBeVisible();
      await page.keyboard.press("Escape");
      console.log("PASS synthetic OpenCode model search without sending a message");
      writeFileSync(path.join(home, "opencode", "fixture-unconfigured"), "");
      await page.goto(origin + "/settings/general");
      await ui("settings-sidebar").waitFor();
      if (!(await ui("settings-host-section-providers").isVisible()))
        await click("settings-host-" + readFileSync(path.join(home, "server-id"), "utf8").trim());
      await click("settings-host-section-providers");
      await click("provider-row-opencode");
      await click("provider-refresh");
      await expect
        .poll(() => cli("provider", "ls").entries.find((r) => r.provider === "opencode").status)
        .toBe("error");
      await expect(ui("provider-status")).toHaveAttribute("role", "button");
      await click("provider-status");
      await expect(ui("provider-error")).toContainText("OpenCode reports no connected providers");
      assert.equal(
        cli("provider", "ls").entries.find((r) => r.provider === "opencode").models,
        undefined,
      );
      await expect(page.getByTestId("provider-shown-model-opencode/fixture-free")).toHaveCount(0);
      console.log("PASS synthetic unconfigured OpenCode diagnosis and stale catalog removal");
      continue;
    }
    if (scenario === "git" && covers("settings")) {
      const { preferences } = await import("./preferences.mjs");
      await preferences({
        page,
        origin,
        shots: process.env.BYSPACE_TEST_SHOTS,
        nativeTts: /-tags=[^\r\n]*\bbyspace_tts\b/.test(buildInfo),
      });
      if (preferencesOnly) continue;
      await page.goto(origin);
    }
    await click("sidebar-add-project");
    if (scenario === "plain") {
      await ui("add-project-flow-input").fill(root.slice(0, -4));
      const suggested = ui("add-project-flow-folder-" + encodeURIComponent(root));
      await expect(suggested).toContainText("ExampleProject");
      await suggested.click();
      if (await ui("add-project-flow-submit").isVisible()) await click("add-project-flow-submit");
      console.log("PASS local project directory suggestions");
    } else {
      await ui("add-project-flow-input").fill(root);
      await click("add-project-flow-submit");
    }
    await page.getByText("ExampleProject", { exact: true }).first().waitFor();
    await page.reload();
    await page.getByText("ExampleProject", { exact: true }).first().waitFor();
    assert.equal(cli("project", "ls").projects.length, 1);
    if (projectRemoval && scenario === "plain") {
      const { checkRemoval } = await import("./project-removal.mjs");
      await checkRemoval({ page, click, cli, root, home });
      continue;
    }
    await click("sidebar-global-new-workspace");
    if (scenario !== "plain") {
      await click("workspace-create-isolation-trigger");
      await click("workspace-create-isolation-" + (scenario === "git" ? "local" : "worktree"));
      if (scenario === "worktree" && (await ui("new-workspace-ref-picker-trigger").isVisible())) {
        await click("new-workspace-ref-picker-trigger");
        await click("new-workspace-ref-picker-branch-main");
      }
    }
    for (const id of [
      "new-workspace-launch-trigger",
      "new-workspace-launch-option-blank",
      "new-workspace-launch-submit",
    ])
      await click(id);
    const toggle = ui("workspace-explorer-toggle");
    await toggle.waitFor();
    const { entries } = cli("workspace", "ls");
    assert.equal(entries.length, 1);
    await page.reload();
    await toggle.waitFor();
    assert.equal(cli("workspace", "ls").entries[0].id, entries[0].id);
    if (scenario === "plain" && covers("files")) {
      await page.mouse.move(900, 600);
      const fresh = page
        .getByTestId(/^sidebar-workspace-row-/)
        .filter({ visible: true })
        .first();
      await expect(fresh.getByText("now", { exact: true })).toBeVisible();
      if (process.env.BYSPACE_TEST_SHOTS)
        await page.screenshot({
          path: path.join(process.env.BYSPACE_TEST_SHOTS, "parity-now.png"),
        });
      console.log("PASS blank workspace shows now after reload");
    }
    if (scenario === "worktree") {
      const loc = path.resolve(entries[0].workspaceDirectory);
      assert.notEqual(loc, root);
      assert.ok(loc.startsWith(sandbox + path.sep));
      assert.equal(readFileSync(path.join(loc, "audit.ts"), "utf8"), readFileSync(source, "utf8"));
      const trees = cli("worktree", "ls", "--cwd", root).worktrees;
      assert.equal(trees.length, 1);
      assert.equal(path.resolve(trees[0].worktreePath), loc);
      assert.equal(run(git, "worktree", "list", "--porcelain").match(/^worktree /gm).length, 2);
      console.log("PASS Worktree creation, project and workspace reload, CLI and Git agree");
      if (projectRemoval) {
        const { checkRemoval } = await import("./project-removal.mjs");
        await checkRemoval({ page, click, cli, root, home, entry: entries[0], trees });
      }
      continue;
    }
    if (projectRemoval && scenario === "git") {
      const { checkRemoval } = await import("./project-removal.mjs");
      await checkRemoval({ page, click, cli, root, home, entry: entries[0] });
      continue;
    }
    assert.equal(path.resolve(entries[0].workspaceDirectory), root);
    if (scenario === "git") writeFileSync(path.join(root, "second.txt"), "after\n");
    if (scenario === "git") assert.deepEqual(cli("worktree", "ls", "--cwd", root).worktrees, []);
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
    const extraLines =
      scenario === "git" && covers("changes")
        ? Array.from({ length: 240 }, (_, i) => "// synthetic line " + (i + 1) + "\n").join("")
        : "";
    await editor.fill("const after = true;\n" + extraLines);
    await expect
      .poll(() => readFileSync(source, "utf8"), { timeout: 10000 })
      .toContain("const after");
    if (scenario === "plain") {
      await checkPlain();
      continue;
    }
    async function checkPlain() {
      await page.reload();
      await toggle.waitFor();
      if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
      await tab("files");
      await ui("file-explorer-tree-scroll").getByText("audit.ts", { exact: true }).first().click();
      await expect(editor).toContainText("const after");
      if (covers("files")) {
        const tree = ui("file-explorer-tree-scroll");
        const entry = (name) => tree.getByText(name, { exact: true }).first();
        const nameInput = ui("file-explorer-name-input");
        const saveName = async (name) => {
          await nameInput.fill(name);
          await nameInput.press("Enter");
        };
        await click("files-new-folder");
        await nameInput.press("Tab");
        await expect(nameInput).toBeHidden();
        await click("files-new-file");
        await saveName("audit.ts");
        await expect(page.getByText('"audit.ts" already exists', { exact: true })).toBeVisible();
        assert.match(readFileSync(source, "utf8"), /const after/);
        await click("files-new-folder");
        await saveName("Notes");
        await entry("Notes").click({ button: "right" });
        await page.getByText("New file", { exact: true }).click();
        await saveName("child.txt");
        await entry("child.txt").click({ button: "right" });
        await page.getByText("Rename", { exact: true }).click();
        await saveName("draft.txt");
        await expect(entry("child.txt")).toBeHidden();
        await expect(entry("draft.txt")).toBeVisible();
        assert.deepEqual(readdirSync(path.join(root, "Notes")), ["draft.txt"]);
        await entry("Notes").click({ button: "right" });
        await page.getByText("Collapse folder", { exact: true }).click();
        await expect(entry("draft.txt")).toBeHidden();
        await entry("Notes").click();
        await expect(entry("draft.txt")).toBeVisible();
        writeFileSync(path.join(root, "Notes", "guide.md"), "outside edit\n");
        await click("files-refresh");
        await expect(entry("guide.md")).toBeVisible();
        for (const copy of ["guide copy.md", "guide copy 2.md"]) {
          await entry("guide.md").click({ button: "right" });
          await click(/file-explorer-row-\d+-duplicate$/);
          await expect(entry(copy)).toBeVisible();
          assert.equal(readFileSync(path.join(root, "Notes", copy), "utf8"), "outside edit\n");
        }
        console.log("PASS refresh expanded folder and duplicate twice without overwrite");
        console.log("PASS create, collision, rename, collapse and expand");
        const { checkFiles } = await import("./desktop-parity.mjs");
        await checkFiles({ page, ui, click, root, entry });
      }
      if (covers("menu")) {
        // Retain the upstream header menu and Escape assertions without seeding a daemon.
        const menu = ui("workspace-header-menu");
        await click("workspace-header-menu-trigger");
        const copyPath = menu.getByRole("menuitem", { name: "Copy workspace path" });
        await expect(copyPath).toBeVisible();
        await expect(menu.getByRole("menuitem", { name: "Commit" })).toHaveCount(0);
        await page.keyboard.press("Escape");
        await expect(menu).toBeHidden();
        // Both clipboard paths stay inside this disposable page. Never read the OS clipboard.
        await page.evaluate(() => {
          Object.defineProperty(navigator, "clipboard", {
            configurable: true,
            value: {
              writeText: async () => {
                throw new Error("denied");
              },
            },
          });
          const original = document.execCommand.bind(document);
          document.execCommand = (command, ...args) =>
            command.toLowerCase() === "copy" ? false : original(command, ...args);
        });
        await click("workspace-header-menu-trigger");
        await copyPath.click();
        await page.getByText("Copy failed", { exact: true }).first().waitFor();
        await page.evaluate(() => {
          navigator.clipboard.writeText = async (value) => {
            window.fixtureCopy = value;
          };
        });
        await click("workspace-header-menu-trigger");
        await copyPath.click();
        await expect
          .poll(() => page.evaluate(() => window.fixtureCopy))
          .toBe(root.split(path.sep).join("/"));
        console.log("PASS workspace menu Escape, refused clipboard and exact synthetic copy");
      }
      if (covers("workspace")) {
        const serverId = readFileSync(path.join(home, "server-id"), "utf8").trim();
        const workspaceId = entries[0].id;
        const key = serverId + ":" + workspaceId;
        const row = page.getByTestId("sidebar-workspace-row-" + key);
        // The sidebar hides and restores rows optimistically. Verify the committed
        // transitions on the same Go host before reloading or seeding archived rows.
        const hostState = () => {
          const entry = cli("workspace", "ls").entries.find((w) => w.id === workspaceId);
          if (!entry) return "absent";
          return entry.archivingAt ? "archiving" : "active";
        };
        const shot = async (name) => {
          if (process.env.BYSPACE_TEST_SHOTS)
            await page.screenshot({
              path: path.join(process.env.BYSPACE_TEST_SHOTS, "feedback-" + name + ".png"),
            });
        };
        const archiveRow = async () => {
          if (feedback) hold = "archive_workspace_request";
          page.once("dialog", (d) => void d.accept());
          await row.hover();
          await click("sidebar-workspace-archive-button-" + key);
          await expect(row).toBeHidden();
          if (feedback) {
            await expect(ui("workspace-archived-toast")).toContainText("Archiving...");
            await shot("archiving");
            await forwardHeldRequest();
          }
          await expect.poll(hostState).toBe("absent");
          await expect(ui("workspace-archived-toast")).toContainText("Workspace archived");
        };
        if (pagination) {
          await archiveRow();
          await pagination.verify({
            page,
            home,
            serverId,
            workspaceId,
            hostState,
            shots: process.env.BYSPACE_TEST_SHOTS,
          });
          return;
        }
        const renameWorkspace = async () => {
          await row.hover();
          await click(/^sidebar-workspace-kebab-/);
          await click(/^sidebar-workspace-menu-rename-/);
          const input = ui(/^sidebar-workspace-rename-input-/);
          await expect(input).toBeFocused();
          return input;
        };
        const cancel = await renameWorkspace();
        await cancel.fill("Discard me");
        await cancel.press("Escape");
        await expect(row).not.toContainText("Discard me");
        const title = await renameWorkspace();
        await title.fill("Draft workspace");
        await title.press("Enter");
        await expect(row).toContainText("Draft workspace");
        await page.reload();
        await expect(row).toContainText("Draft workspace", { timeout: 15000 });
        console.log("PASS workspace rename Escape, Enter and reload");
        const labels = async () => {
          await row.hover();
          await click(/^sidebar-workspace-kebab-/);
          await click(/^sidebar-workspace-menu-labels-/);
        };
        await labels();
        await click("workspace-label-picker-create");
        await ui("workspace-label-picker-create-name").fill("Urgent");
        await click("workspace-label-swatch-red");
        const urgent = ui("workspace-label-picker-row-Urgent");
        await expect(urgent).toBeHidden();
        await click("workspace-label-picker-create-submit");
        await expect(urgent).toHaveAttribute("aria-checked", "true");
        await page.keyboard.press("Escape");
        await page.reload();
        await toggle.waitFor();
        await labels();
        await expect(urgent).toHaveAttribute("aria-checked", "true");
        await urgent.click();
        await expect(urgent).toHaveAttribute("aria-checked", "false");
        await page.keyboard.press("Escape");
        console.log("PASS create, reload and remove workspace label");
        if (!feedback) {
          await click("sidebar-display-preferences-menu");
          await click("sidebar-display-label-filter");
          await click("sidebar-label-manage");
          const search = ui("workspace-label-manager-search");
          await search.fill("rgen");
          await ui("workspace-label-manager-label-Urgent").hover();
          await click("workspace-label-manager-edit-Urgent");
          await ui("workspace-label-manager-name").fill("Priority");
          await click("workspace-label-manager-save");
          await expect(search).toHaveValue("");
          try {
            await expect(ui("workspace-label-manager-label-Priority")).toBeVisible();
          } finally {
            await shot("label-rename");
          }
          await page.reload();
          await toggle.waitFor();
          console.log("PASS filtered label rename returns to unfiltered manager");
          if (process.argv.includes("--label-manager")) return;
        }
        await archiveRow();
        if (feedback) hold = "workspace.archive.undo.request";
        await page.getByRole("button", { name: /^Undo/ }).click();
        await expect(row).toBeVisible();
        if (feedback) {
          await expect(ui("workspace-undo-pending")).toContainText("Restoring");
          await expect(ui("workspace-undo-confirmed")).toBeHidden();
          assert.equal(hostState(), "absent");
          await shot("pending");
          await forwardHeldRequest();
        }
        await expect(ui("workspace-undo-confirmed")).toHaveText("Archive undone");
        if (feedback) await shot("confirmed");
        await expect.poll(hostState).toBe("active");
        await page.reload();
        await expect(row).toBeVisible({ timeout: 15000 });
        assert.equal(cli("workspace", "ls").entries[0].id, entries[0].id);
        assert.match(readFileSync(source, "utf8"), /const after/);
        await expect(row).toContainText("Draft workspace");
        console.log("PASS archive, Undo and reload preserve workspace identity and files");
        await archiveRow();
        if (feedback) {
          missing = true;
          hold = "workspace.archive.undo.request";
          await page.getByRole("button", { name: /^Undo/ }).click();
          await expect(ui("workspace-undo-pending")).toBeVisible();
          await forwardHeldRequest();
          await expect(
            page.getByText("Couldn't undo the archive", { exact: true }).first(),
          ).toBeVisible();
          await expect(row).toBeHidden();
          assert.equal(hostState(), "absent");
          await shot("refused");
          console.log(
            "PASS held requests: archiving, restoring before Go, confirmed after Go and rejection rollback",
          );
        }
        const { checkArchive } = await import("./archive.mjs");
        await checkArchive({
          page,
          home,
          workspaceId,
          serverId,
          hostState,
          screenshots: process.env.BYSPACE_TEST_SHOTS,
        });
        await page.reload();
        await expect(row).toContainText("Draft workspace", { timeout: 15000 });
        assert.equal(cli("workspace", "ls").entries[0].id, entries[0].id);
        assert.match(readFileSync(source, "utf8"), /const after/);
      }
      if (covers("project")) {
        await page.goto(origin + "/settings/general");
        await ui("settings-sidebar").waitFor();
        if (!(await ui("settings-host-section-projects").isVisible()))
          await click("settings-host-" + readFileSync(path.join(home, "server-id"), "utf8").trim());
        await click("settings-host-section-projects");
        const button = (name) => page.getByRole("button", { name, exact: true });
        await button("Edit ExampleProject").click();
        await button("Edit project").click();
        await page.getByRole("textbox", { name: "Project name", exact: true }).fill("Local Notes");
        await button("Save changes").click();
        await expect(page.getByText("Project updated", { exact: true })).toBeVisible();
        await page.reload();
        await expect(page.getByText("Local Notes", { exact: true }).first()).toBeVisible({
          timeout: 15000,
        });
        assert.ok(JSON.stringify(cli("project", "ls").projects[0]).includes("Local Notes"));
        console.log("PASS Project settings rename and reload");
        if (process.argv.includes("--direct-projects")) {
          const { directProjects } = await import("./project-local.mjs");
          await directProjects({ page, origin, ui, click, sandbox, cli });
          return;
        }
        const { reviewFilter } = await import("./project-filter.mjs");
        await reviewFilter({
          page,
          origin,
          ui,
          click,
          sandbox,
          cli,
          firstId: entries[0].id,
          shots: process.env.BYSPACE_TEST_SHOTS,
        });
      }
      if (covers("files")) {
        const { checkTimes } = await import("./desktop-parity.mjs");
        await checkTimes({ page, click, home, id: entries[0].id });
      }
      console.log("PASS non-Git project, Files browse/edit, disk and refresh");
    }
    if (covers("changes")) {
      assert.match(
        run(git, "diff", "--", "audit.ts"),
        /-const before = true;\r?\n\+const after = true;/,
      );
      assert.match(run(git, "diff", "--", "second.txt"), /-before\r?\n\+after/);
      await tab("changes_tree");
      await page
        .locator('[data-testid^="diff-tree-file-"][data-testid$="-toggle"]')
        .filter({ visible: true })
        .first()
        .click();
      await ui("working-diff-panel").waitFor();
      await expect(ui("changes-tree-panel")).toContainText("audit.ts");
      await expect(ui("changes-tree-panel")).toContainText("second.txt");
      console.log("PASS Git multi-file changes");
      const { reviewFiles } = await import("./file-review.mjs");
      await reviewFiles({ page, ui, root, tab, shots: process.env.BYSPACE_TEST_SHOTS });
      const { reviewLocalGit } = await import("./local-git.mjs");
      await reviewLocalGit({
        page,
        ui,
        root,
        tab,
        git: (...args) => run(git, ...args).trim(),
        shots: process.env.BYSPACE_TEST_SHOTS,
      });
    }
    if (covers("import")) {
      if (process.argv.includes("--empty-import")) {
        const { emptyImport, versionBadge } = await import("./project-local.mjs");
        await emptyImport({ page, ui, click });
        await versionBadge({ page, ui, click, origin, home });
        continue;
      }
      const sessions = path.join(sandbox, ".pi", "agent", "sessions", "fixture");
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
          message: {
            role: "assistant",
            content: [{ type: "text", text: "Synthetic import reply" }],
          },
        },
      ];
      if (process.argv.includes("--static-pi")) {
        const { staticPi } = await import("./static-pi.mjs");
        await staticPi({ page, ui, click, root, home, sandbox, cli, sessions, transcript });
        continue;
      }
      writeFileSync(
        path.join(sessions, "fixture.jsonl"),
        transcript.map((row) => JSON.stringify(row)).join("\n") + "\n",
      );
      const { searchImport, checkSetup } = await import("./project-local.mjs");
      await searchImport({ page, ui, click, root, sessions, transcript });
      // Same interaction as add-changed-file-to-chat.spec.ts using an imported local transcript.
      // Nothing is sent to the provider.
      const composer = ui("message-input-root");
      await expect(composer).toBeVisible({ timeout: 15000 });
      if ((await toggle.getAttribute("aria-expanded")) !== "true") await toggle.click();
      await tab("files");
      const sourceRow = ui("file-explorer-tree-scroll")
        .getByText("second.txt", { exact: true })
        .first();
      await expect(sourceRow).toBeVisible();
      const row = await sourceRow.boundingBox();
      const target = await composer.boundingBox();
      assert.ok(row && target);
      const x = row.x + row.width / 2,
        y = row.y + row.height / 2;
      async function dragFile(cancel) {
        await page.mouse.move(x, y);
        await page.mouse.down();
        try {
          await page.mouse.move(x - 12, y);
          await expect(ui("workspace-file-drag-preview")).toContainText("second.txt");
          if (cancel) await page.keyboard.press("Escape");
          else
            await page.mouse.move(target.x + target.width / 2, target.y + target.height / 2, {
              steps: 12,
            });
        } finally {
          await page.mouse.up();
        }
        await expect(page.getByTestId("workspace-file-drag-preview")).toHaveCount(0);
        await expect(page.getByTestId("composer-workspace-file-attachment-pill")).toHaveCount(
          cancel ? 0 : 1,
        );
      }
      await dragFile(true);
      await dragFile(false);
      await expect(ui("composer-workspace-file-attachment-pill")).toContainText("second.txt");
      await expect(page.getByTestId("workspace-tab-file_second.txt")).toHaveCount(0);
      console.log(
        "PASS explorer drag, Escape cancellation and composer attachment without opening a tab",
      );
      const imported = cli("agent", "ls").entries;
      assert.equal(imported.length, 1);
      assert.equal(imported[0].agent.workspaceId, entries[0].id);
      assert.equal(imported[0].agent.provider, "pi");
      assert.equal(imported[0].agent.title, "Copper Ledger");
      await checkSetup({ page, ui, click, root, git: (...args) => run(git, ...args) });
      assert.equal(cli("workspace", "ls").entries.length, 1);
    }
    if (covers("settings")) {
      const { versionBadge } = await import("./project-local.mjs");
      await versionBadge({ page, ui, click, origin, home });
      await page.goto(origin + "/settings/general");
      await ui("settings-sidebar").waitFor();
      if (!(await ui("settings-host-section-tools").isVisible()))
        await click("settings-host-" + readFileSync(path.join(home, "server-id"), "utf8").trim());
      await click("settings-host-section-providers");
      await expect(ui("provider-row-codex")).toContainText("Not installed");
      await click("provider-row-codex");
      await expect(ui("provider-status")).toContainText("Not installed");
      await click("settings-host-section-usage");
      await page.getByText("No usage data", { exact: true }).first().waitFor();
      assert.deepEqual(cli("usage", "ls"), []);
      console.log("PASS missing Codex CLI and empty usage agree with local CLI");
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
      await page.goto(origin + "/settings/appearance");
      const dark = page
        .getByRole("radiogroup", { name: "Theme" })
        .getByRole("radio", { name: "Dark", exact: true });
      await dark.click();
      await expect(dark).toBeChecked();
      const font = page.getByRole("textbox", { name: "Content font size", exact: true });
      await font.fill("21");
      await font.press("Tab");
      await page.reload();
      await expect(dark).toBeChecked();
      await expect(font).toHaveValue("21");
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(dark).toBeVisible();
      await expect
        .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
        .toBeLessThanOrEqual(390);
      console.log("PASS appearance persistence and compact layout");
      console.log("PASS prompt persistence and reset");
    }
  } finally {
    await browser?.close();
    if (started) stopFixture(cli);
    rmSync(sandbox, { recursive: true, force: true, maxRetries: 10, retryDelay: 150 });
  }
}
