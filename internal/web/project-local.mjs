import { expect } from "@playwright/test";
import { randomUUID } from "node:crypto";
import { mkdirSync, writeFileSync, readFileSync } from "node:fs";
import path from "node:path";

const shot = async (page, name) => {
  const dir = process.env.BYSPACE_TEST_SHOTS;
  if (dir) await page.screenshot({ path: path.join(dir, "local-" + name + ".png") });
};

export async function directProjects({ page, origin, ui, click, sandbox, cli }) {
  const projects = () => cli("project", "ls").projects;
  const before = projects().length;
  // Vary timing relative to the directory debounce, including a fresh sibling listing.
  const timings = [0, 0, 50, 220, 310, 0, 450, 0];
  for (const [i, delay] of timings.entries()) {
    const dir = path.join(sandbox, "Test Notes " + i);
    mkdirSync(dir);
    await page.goto(origin);
    await click("sidebar-add-project");
    const input = ui("add-project-flow-input");
    if (i === 2 || i === 5) {
      await input.fill(dir.slice(0, -1));
      await ui("add-project-flow-folder-" + encodeURIComponent(dir)).waitFor();
    }
    await input.fill(dir);
    if (delay) await page.waitForTimeout(delay);
    if (i === 4 || i === 5) await input.press("Enter");
    else await click("add-project-flow-submit");
    await expect(input).toBeHidden();
    await expect(ui("new-workspace-project-picker-trigger")).toContainText("Test Notes " + i);
    const all = projects();
    expect(all.length).toBe(before + i + 1);
    expect(all.filter((project) => project.projectRootPath === dir)).toHaveLength(1);
    console.log("registered", i, delay);
  }
  await shot(page, "direct");
  console.log("PASS exact spaced paths, immediate and delayed button and Enter");
}

export async function searchImport({ page, ui, click, root, sessions, transcript }) {
  for (const [file, title, cwd] of [
    ["ledger", "Copper Ledger", root],
    ["garden", "Garden Plan", root],
    ["outside", "Copper Outside", path.dirname(root)],
  ]) {
    const rows = [
      { ...transcript[0], cwd, id: randomUUID() },
      { ...transcript[1], message: { role: "user", content: "Prompt " + file } },
      {
        ...transcript[2],
        message: { role: "assistant", content: [{ type: "text", text: "Reply " + file }] },
      },
      { type: "session_info", id: "info", parentId: "a1", name: title },
      {
        type: "session_info",
        id: "auto",
        parentId: "info",
        name: "Generated title",
        autoTitle: true,
      },
    ];
    writeFileSync(
      path.join(sessions, file + ".jsonl"),
      rows.map((v) => JSON.stringify(v)).join("\n") + "\n",
    );
  }
  await page.getByRole("button", { name: "Workspace actions" }).click();
  await click("workspace-header-import-agent");
  const initial = page.viewportSize();
  const sheet = ui("import-session-sheet");
  const input = ui("import-session-search");
  const named = (name) => page.getByText(name, { exact: true }).filter({ visible: true }).first();
  try {
    await click("import-session-filter-trigger");
    await page.getByText("Pi", { exact: true }).filter({ visible: true }).last().click();
    await expect(ui("import-session-filter-trigger")).toContainText("Pi");
    for (const width of [initial.width, 390]) {
      await page.setViewportSize({ width, height: initial.height });
      await expect(input).toBeVisible();
      await expect(named("Garden Plan")).toBeVisible();
      await input.fill("cOpPer");
      await expect(named("Garden Plan")).toHaveCount(0);
      await expect(named("Copper Ledger")).toBeVisible();
      await expect(named("Copper Outside")).toHaveCount(0);
      await expect(named("Could not load Codex sessions")).toHaveCount(0);
      await named("Copper Ledger").scrollIntoViewIfNeeded();
      await shot(page, "search-" + width);
      await input.fill("nonexistent fixture");
      await expect(named("No sessions match your search.")).toBeVisible();
      await shot(page, "empty-" + width);
      await input.fill("");
      await expect(named("Garden Plan")).toBeVisible();
    }
    await page.setViewportSize(initial);
    await input.fill("Synthetic import request");
    await expect(named("Garden Plan")).toHaveCount(0);
    await expect(named("Synthetic import request")).toBeVisible();
    await input.fill("  COPPER    ledger ");
    await expect(named("Garden Plan")).toHaveCount(0);
    await named("Copper Ledger").click();
    await page.getByText("Reply ledger", { exact: false }).first().waitFor();
    console.log(
      "PASS scoped Pi title search, no matches, clear, wide and narrow, selected transcript",
    );
  } catch (error) {
    await shot(page, "search-failure");
    console.log((await sheet.innerText({ timeout: 1500 }).catch(() => "")).slice(0, 350));
    throw error;
  }
}

export async function checkSetup({ page, ui, click, root, git }) {
  const file = path.join(root, "byspace.json");
  const setup = ui("worktree-setup-input");
  const warning = page.getByText("Commit byspace.json changes", { exact: true });
  try {
    await page
      .getByTestId(/^sidebar-project-row-/)
      .filter({ visible: true })
      .first()
      .click({ button: "right" });
    await page
      .getByTestId(/^sidebar-project-menu-open-settings-/)
      .filter({ visible: true })
      .first()
      .click();
    await setup.waitFor();
    await expect(warning).toHaveCount(0);
    const marker = "# synthetic metadata only";
    await setup.fill(marker);
    await click("save-button");
    await expect(warning).toBeVisible();
    expect(JSON.stringify(JSON.parse(readFileSync(file, "utf8")).worktree.setup)).toContain(marker);
    await warning.scrollIntoViewIfNeeded();
    await expect(warning).toBeInViewport();
    await shot(page, "setup-saved");
    git("add", "--", "byspace.json");
    await page.reload();
    await setup.waitFor();
    await expect(warning).toBeVisible();
    await warning.scrollIntoViewIfNeeded();
    await expect(warning).toBeInViewport();
    await shot(page, "setup-staged");
    git(
      "-c",
      "user.name=Fixture",
      "-c",
      "user.email=fixture@example.invalid",
      "commit",
      "-m",
      "fixture metadata",
      "--",
      "byspace.json",
    );
    await page.reload();
    await setup.waitFor();
    await expect(warning).toHaveCount(0);
    await expect(setup).toHaveValue(marker);
    await setup.scrollIntoViewIfNeeded();
    await shot(page, "setup-committed");
    console.log("PASS Setup warning on save, persists when staged, clears after local commit");
  } catch (error) {
    await shot(page, "setup-failure");
    throw error;
  }
}

export async function emptyImport({ page, ui, click }) {
  await page.getByRole("button", { name: "Workspace actions" }).click();
  await click("workspace-header-import-agent");
  try {
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await expect(ui("import-session-search")).toBeVisible();
      await expect(page.getByText("No recent sessions to import.", { exact: true })).toBeVisible();
      await expect(page.getByText(/Could not load .* sessions|CLI not found/)).toHaveCount(0);
      await shot(page, "no-cli-" + width);
    }
    console.log("PASS no default CLIs, ordinary empty list at 1440 and 390");
  } catch (error) {
    await shot(page, "no-cli-failure");
    throw error;
  }
}

export async function versionBadge({ page, ui, click, origin, home }) {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(origin + "/settings/general");
  await ui("settings-sidebar").waitFor();
  if (!(await ui("settings-host-section-daemon").isVisible()))
    await click("settings-host-" + readFileSync(path.join(home, "server-id"), "utf8").trim());
  await click("settings-host-section-daemon");
  const version = JSON.parse(
    readFileSync(new URL("../../package.json", import.meta.url), "utf8"),
  ).version;
  await expect(ui("host-page-identity")).toContainText("v" + version);
  await shot(page, "daemon");
  console.log("PASS daemon badge v" + version);
}
