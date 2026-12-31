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
assert.match(
  execFileSync("go", ["version", "-m", exe], { encoding: "utf8" }),
  /path\s+github.com\/ByteTrue\/byspace\/cmd\/byspace/,
);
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
const shard = process.env.PLAYWRIGHT_SHARD;
if (shard !== undefined && !/^[1-8]\/8$/.test(shard))
  throw new Error("Expected PLAYWRIGHT_SHARD 1/8 through 8/8");
const selected = shard && groups[Number(shard[0]) - 1];
const covers = (name) => !selected || selected[1] === name;
for (const scenario of selected ? [selected[0]] : ["git", "plain", "worktree"]) {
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
    if (scenario !== "plain") {
      writeFileSync(path.join(root, "second.txt"), "before\n");
      run(git, "init", "-b", "main");
      run(git, "add", "audit.ts", "second.txt");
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
    await editor.fill("const after = true;\n");
    await expect
      .poll(() => readFileSync(source, "utf8"), { timeout: 10000 })
      .toContain("const after");
    if (scenario === "plain") {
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
        const row = ui(/^sidebar-workspace-row-/);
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
        page.once("dialog", (d) => void d.accept());
        await row.hover();
        await click(/^sidebar-workspace-archive-button-/);
        await expect(row).toBeHidden();
        await page.getByRole("button", { name: /^Undo/ }).click();
        await expect(row).toBeVisible();
        await page.reload();
        await expect(row).toBeVisible({ timeout: 15000 });
        assert.equal(cli("workspace", "ls").entries[0].id, entries[0].id);
        assert.match(readFileSync(source, "utf8"), /const after/);
        await expect(row).toContainText("Draft workspace");
        console.log("PASS archive, Undo and reload preserve workspace identity and files");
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
      }
      console.log("PASS non-Git project, Files browse/edit, disk and refresh");
      continue;
    }
    if (covers("changes")) {
      assert.match(run(git, "diff", "--", "audit.ts"), /\+const after/);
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
    }
    if (covers("import")) {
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
          message: {
            role: "assistant",
            content: [{ type: "text", text: "Synthetic import reply" }],
          },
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
      for (const cancel of [true, false]) {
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
      await expect(ui("composer-workspace-file-attachment-pill")).toContainText("second.txt");
      await expect(page.getByTestId("workspace-tab-file_second.txt")).toHaveCount(0);
      console.log(
        "PASS explorer drag, Escape cancellation and composer attachment without opening a tab",
      );
      const imported = cli("agent", "ls").entries;
      assert.equal(imported.length, 1);
      assert.equal(imported[0].agent.workspaceId, entries[0].id);
      assert.equal(imported[0].agent.provider, "pi");
      assert.equal(cli("workspace", "ls").entries.length, 1);
    }
    if (covers("settings")) {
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
    if (started) cli("daemon", "stop");
    rmSync(sandbox, { recursive: true, force: true, maxRetries: 10, retryDelay: 150 });
  }
}
