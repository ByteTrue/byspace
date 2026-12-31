import { randomUUID } from "node:crypto";
import { mkdirSync, writeFileSync, readFileSync } from "node:fs";
import path from "node:path";
import { DatabaseSync } from "node:sqlite";
import { expect } from "@playwright/test";

export async function staticPi({
  page,
  ui,
  click,
  root,
  home,
  sandbox,
  cli,
  sessions,
  transcript,
}) {
  const current = page.url();
  const other = path.join(sandbox, "OtherDemo");
  mkdirSync(other);
  await click("sidebar-add-project");
  await ui("add-project-flow-input").fill(other);
  await click("add-project-flow-submit");
  await expect(ui("new-workspace-project-picker-trigger")).toContainText("OtherDemo");
  for (const id of [
    "new-workspace-launch-trigger",
    "new-workspace-launch-option-blank",
    "new-workspace-launch-submit",
  ])
    await click(id);
  await ui("workspace-explorer-toggle").waitFor();
  await expect
    .poll(() => cli("workspace", "ls").entries.map((w) => w.workspaceDirectory))
    .toContain(other);
  await page.goto(current);
  await ui("workspace-explorer-toggle").waitFor();
  const files = new Map();
  const ids = [];
  for (const [cwd, name, first, last] of [
    [root, "Orchid", "Greenhouse delta", "Late petals"],
    [root, "", "Violet plain", "Evening bloom"],
    [other, "Iris outside", "Other project", "Other notes"],
    [path.join(sandbox, "Unregistered"), "Nectar hidden", "Do not list", "Hidden"],
  ]) {
    const id = randomUUID();
    ids.push(id);
    const rows = [
      { ...transcript[0], id, cwd },
      { ...transcript[1], message: { role: "user", content: first } },
      { ...transcript[2], message: { role: "assistant", content: "Assistant only" } },
      { type: "message", id: "u2", parentId: "a1", message: { role: "user", content: last } },
      ...(name ? [{ type: "session_info", id: "label", parentId: "u2", name }] : []),
    ];
    const file = path.join(sessions, id + ".jsonl");
    files.set(file, rows.map((row) => JSON.stringify(row)).join("\n") + "\n");
    writeFileSync(file, files.get(file));
  }
  const shot = async (key) => {
    if (process.env.BYSPACE_TEST_SHOTS)
      await page.screenshot({
        path: path.join(process.env.BYSPACE_TEST_SHOTS, "pi-" + key + ".png"),
      });
  };
  const field = ui("import-session-search");
  const rows = page.getByTestId(/^import-session-session-pi-/);
  const verify = async (...indexes) => {
    await expect(rows).toHaveCount(indexes.length);
    for (const i of indexes) await expect(ui("import-session-session-pi-" + ids[i])).toBeVisible();
    await expect(
      page.getByText(/Could not load .* sessions|Select an active workspace/),
    ).toHaveCount(0);
  };
  try {
    await page.getByRole("button", { name: "Workspace actions" }).click();
    await click("workspace-header-import-agent");
    await field.waitFor();
    await verify(0, 1);
    await expect(rows.filter({ hasText: "Orchid" })).toHaveCount(1);
    await expect(rows.filter({ hasText: "Violet plain" })).toHaveCount(1);
    await shot("scoped");
    for (const [query, i] of [
      ["oRChid", 0],
      ["Violet", 1],
      ["delta", 0],
      ["evening", 1],
    ]) {
      await field.fill(query);
      await verify(i);
      await shot(query);
    }
    for (const query of ["Assistant only", "Iris"]) {
      await field.fill(query);
      await expect(page.getByText("No sessions match your search.", { exact: true })).toBeVisible();
    }
    await shot("empty");
    console.log("PASS no CLI scoped Pi titles, fallback, first and last user prompts, empty state");
    await click("import-session-show-all");
    await verify(2);
    await shot("all-search");
    await field.fill("");
    await verify(0, 1, 2);
    await click("import-session-refresh");
    await verify(0, 1, 2);
    await shot("all");
    await page.setViewportSize({ width: 390, height: 844 });
    await field.fill("OtherDemo");
    await verify(2);
    await shot("mobile");
    await field.fill("Nectar");
    await expect(page.getByText("No sessions match your search.", { exact: true })).toBeVisible();
    await field.fill("");
    await verify(0, 1, 2);
    for (const [file, body] of files) expect(readFileSync(file, "utf8")).toBe(body);
    const db = new DatabaseSync(path.join(home, "byspace.db"), { readOnly: true });
    try {
      expect(db.prepare("SELECT count(*) AS n FROM agents").get().n).toBe(0);
    } finally {
      db.close();
    }
    console.log(
      "PASS Show all two active workspaces, exact three IDs, refresh, mobile, no unregistered record, zero agents, files unchanged",
    );
  } catch (err) {
    await shot("failure");
    console.log(
      (
        await ui("import-session-sheet")
          .innerText({ timeout: 1500 })
          .catch(() => "")
      ).slice(0, 400),
    );
    throw err;
  }
}
