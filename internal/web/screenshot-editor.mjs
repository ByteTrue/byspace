// Offline editor test. No page capture bridge, live guest or system clipboard.
import { chromium, expect } from "@playwright/test";
import { build } from "esbuild";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { mkdirSync } from "node:fs";
const root = fileURLToPath(new URL("../../", import.meta.url));
const shots = process.env.BYSPACE_TEST_SHOTS;
if (shots) mkdirSync(shots, { recursive: true });
const bundle = await build({
  stdin: {
    contents:
      'export {editScreenshot} from "./screenshot-editor"; export {copyVisiblePage} from "./capture";',
    resolveDir: path.join(root, "packages/app/src/desktop/browser/pane"),
  },
  bundle: true,
  write: false,
  globalName: "editor",
  format: "iife",
});
const browser = await chromium.launch({ executablePath: process.argv[2] });
try {
  const page = await browser.newPage({ viewport: { width: 900, height: 620 } });
  await page.route("**/*", (route) => route.abort());
  await page.setContent(
    '<body style="background:#293345"><button id="start">Edit screenshot</button><output></output></body>',
  );
  await page.addScriptTag({ content: bundle.outputFiles[0].text });
  await page.evaluate(() => {
    const source = document.createElement("canvas");
    source.width = 1200;
    source.height = 800;
    const c = source.getContext("2d");
    c.fillStyle = "#fafafa";
    c.fillRect(0, 0, 1200, 800);
    c.fillStyle = "#183764";
    c.fillRect(0, 0, 1200, 184);
    c.fillStyle = "white";
    c.font = "bold 40px system-ui";
    c.fillText("Local project", 160, 150);
    for (let i = 0; i < 4; i++) {
      c.fillStyle = "#e0eaf7";
      c.fillRect(160, 213 + i * 116, 880, 96);
      c.fillStyle = "#183764";
      c.font = "32px system-ui";
      c.fillText(["Overview", "Changes", "History", "Settings"][i], 195, 274 + i * 116);
    }
    const png = source.toDataURL().split(",")[1];
    window.writes = [];
    document.querySelector("#start").addEventListener("click", async () => {
      const out = document.querySelector("output");
      out.textContent = "";
      window.controller = new AbortController();
      out.textContent = await editor.copyVisiblePage(
        async () => true,
        async () => png,
        async (data) => window.writes.push(data),
        (data) =>
          editor.editScreenshot(
            data,
            {
              title: "Edit screenshot",
              crop: "Crop",
              box: "Red box",
              copy: "Copy",
              undo: "Undo",
              cancel: "Cancel",
            },
            controller.signal,
          ),
      );
    });
  });
  const click = (name) => page.getByRole("button", { name, exact: true }).click();
  const canvas = page.locator("dialog canvas");
  const drag = async (x, y, u, v) => {
    const r = await canvas.boundingBox();
    await page.mouse.move(r.x + x * r.width, r.y + y * r.height);
    await page.mouse.down();
    await page.mouse.move(r.x + u * r.width, r.y + v * r.height, { steps: 6 });
    await page.mouse.up();
  };
  const start = async () => {
    await click("Edit screenshot");
    await expect(canvas).toBeVisible();
  };
  await start();
  await drag(0.9, 0.9, 0.1, 0.1);
  await expect(canvas).toHaveJSProperty("width", 960);
  await expect(canvas).toHaveJSProperty("height", 640);
  await click("Red box");
  await drag(0.05, 0.39, 0.95, 0.54);
  if (shots) await page.screenshot({ path: path.join(shots, "edit.png") });
  await click("Crop");
  await drag(0.25, 0.25, 0.75, 0.75);
  await expect(canvas).toHaveJSProperty("width", 480);
  await click("Undo");
  await expect(canvas).toHaveJSProperty("width", 960);
  await click("Copy");
  await expect(page.locator("output")).toHaveText("copied");
  const pixels = await page.evaluate(async () => {
    const image = new Image();
    image.src = "data:image/png;base64," + window.writes[0];
    await image.decode();
    const c = document.createElement("canvas");
    c.width = image.width;
    c.height = image.height;
    const ctx = c.getContext("2d");
    ctx.drawImage(image, 0, 0);
    return [
      image.width,
      image.height,
      ...ctx.getImageData(48, 290, 1, 1).data,
      ...ctx.getImageData(0, 0, 1, 1).data,
    ];
  });
  expect(pixels).toEqual([960, 640, 255, 53, 79, 255, 24, 55, 100, 255]);
  console.log("PASS scaled reverse crop, red box, repeated crop, undo and exported PNG pixels");
  await page.setViewportSize({ width: 420, height: 600 });
  for (const action of ["Cancel", "Escape", "abort"]) {
    await start();
    if (action === "Cancel") await click(action);
    if (action === "Escape") await page.keyboard.press("Escape");
    if (action === "abort") await page.evaluate(() => window.controller.abort());
    await expect(page.locator("output")).toHaveText("cancelled");
    await expect(page.locator("dialog")).toHaveCount(0);
  }
  expect(await page.evaluate(() => window.writes.length)).toBe(1);
  console.log("PASS narrow layout cancel, Escape and lifecycle abort leave output untouched");
} finally {
  await browser.close();
}
