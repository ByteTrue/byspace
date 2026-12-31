import { expect } from "@playwright/test";
import { DatabaseSync } from "node:sqlite";
import { readFileSync, writeFileSync } from "node:fs";
import { randomBytes } from "node:crypto";
import path from "node:path";

async function shot(page, name) {
  const dir = process.env.BYSPACE_TEST_SHOTS;
  if (dir) await page.screenshot({ path: path.join(dir, "parity-" + name + ".png") });
}

function asciiPDF() {
  const stream = "BT /F1 16 Tf 30 100 Td (Local garden) Tj ET\n";
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 250 190] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
    "<< /Length " + stream.length + " >>\nstream\n" + stream + "endstream",
    "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
  ];
  let pdf = "%PDF-1.4\n";
  let index = "xref\n0 6\n0000000000 65535 f \n";
  objects.forEach((body, i) => {
    index += String(pdf.length).padStart(10, "0") + " 00000 n \n";
    pdf += i + 1 + " 0 obj\n" + body + "\nendobj\n";
  });
  return Buffer.from(
    pdf + index + "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n" + pdf.length + "\n%%EOF\n",
  );
}

export async function checkFiles({ page, ui, click, root, entry }) {
  const text = path.join(root, "pages.txt");
  const pdf = asciiPDF();
  writeFileSync(text, "First page\fSecond page\n");
  writeFileSync(path.join(root, "minimal.pdf"), pdf);
  await click("files-refresh");
  await entry("pages.txt").click();
  const editor = ui("file-source-editor").locator(".cm-content").filter({ visible: true }).first();
  await expect(editor).toContainText("Second page");
  await editor.click();
  await page.keyboard.press("Control+Home");
  for (let i = 0; i < 11; i++) await page.keyboard.press("ArrowRight");
  for (let i = 0; i < 6; i++) await page.keyboard.press("Shift+ArrowRight");
  await page.keyboard.insertText("Revised");
  await expect
    .poll(() => readFileSync(text, "utf8"), { timeout: 8000 })
    .toBe("First page\fRevised page\n");
  await shot(page, "saved");
  console.log("PASS exact UTF-8 save preserves form feed and LF");
  await entry("minimal.pdf").click();
  await expect(page.getByText("Binary preview unavailable", { exact: true })).toBeVisible();
  await expect(editor).toHaveCount(0);
  await shot(page, "pdf");
  const pending = page.waitForEvent("download", { timeout: 10000 });
  await page.getByRole("button", { name: "Download", exact: true }).first().click();
  const download = await pending;
  expect(download.suggestedFilename()).toBe("minimal.pdf");
  expect(readFileSync(await download.path()).equals(pdf)).toBe(true);
  console.log("PASS ASCII PDF binary preview and byte-identical download", pdf.length);
  await entry("audit.ts").click();
  await expect(editor).toContainText("const after");
}

export async function checkTimes({ page, click, home, id }) {
  const row = (key) =>
    page
      .locator('[data-testid^="sidebar-workspace-row-"][data-testid$=":' + key + '"]')
      .filter({ visible: true })
      .first();
  const open = async (branch) => {
    await click("sidebar-display-preferences-menu");
    await click("sidebar-display-" + branch);
  };
  const close = async () => {
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("sidebar-display-preferences-content")).toHaveCount(0);
  };
  await open("grouping");
  await click("sidebar-grouping-project");
  await close();
  const db = new DatabaseSync(path.join(home, "byspace.db"));
  const ids = [];
  try {
    db.exec("PRAGMA busy_timeout=5000; BEGIN IMMEDIATE");
    const original = JSON.parse(
      db.prepare("SELECT descriptor FROM workspaces WHERE id=? AND archived IS NULL").get(id)
        .descriptor,
    );
    const date = (day) => "2025-10-0" + day + "T12:00:00.000Z";
    for (const [title, created, prompt] of [
      ["Fern", 1, 6],
      ["Iris", 3, null],
      ["Rose", 2, 2],
    ]) {
      const key = "wks_" + randomBytes(8).toString("hex");
      ids.push(key);
      const seq = db.prepare("UPDATE directory_state SET head=head+1 RETURNING head").get().head;
      const w = {
        ...original,
        id: key,
        title,
        name: title,
        createdAt: date(created),
        activityAt: date(created),
        updatedAt: date(created),
        lastUserMessageAt: prompt ? date(prompt) : null,
        syncSeq: seq,
      };
      delete w.statusEnteredAt;
      db.prepare("INSERT INTO workspaces(id,cwd,project,seq,descriptor) VALUES(?,?,?,?,?)").run(
        key,
        w.workspaceDirectory,
        w.projectId,
        seq,
        JSON.stringify(w),
      );
    }
    db.exec("COMMIT");
  } finally {
    db.close();
  }
  await page.reload();
  await expect(row(ids[0])).toBeVisible();
  const order = async () => {
    const positions = await Promise.all(
      ids.map(async (key, i) => [i, (await row(key).boundingBox())?.y]),
    );
    if (positions.some(([, y]) => !Number.isFinite(y))) return [];
    return positions.sort((a, b) => a[1] - b[1]).map(([i]) => i);
  };
  for (const [sort, expected] of [
    ["created", [1, 2, 0]],
    ["lastPrompt", [0, 1, 2]],
  ]) {
    await open("sort");
    await expect(page.getByTestId("sidebar-sort-" + sort)).toBeVisible();
    await shot(page, "menu-" + sort);
    await click("sidebar-sort-" + sort);
    await close();
    await expect.poll(order).toEqual(expected);
    await shot(page, sort);
    await page.reload();
    await expect(row(ids[0])).toBeVisible();
    await expect.poll(order).toEqual(expected);
    console.log("PASS sidebar sort and reload", sort, expected);
  }
}
