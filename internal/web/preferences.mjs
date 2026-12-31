import { expect } from "@playwright/test";
import path from "node:path";
export async function preferences({ page, origin, shots, nativeTts }) {
  const shot = async (name) => {
    if (shots) await page.screenshot({ path: path.join(shots, "prefs-" + name + ".png") });
  };
  const goto = async (s) => {
    await page.goto(origin + "/settings/" + s);
    await page.getByTestId("settings-sidebar").waitFor();
  };
  const button = (name) => page.getByRole("button", { name, exact: true });
  const toggle = (id) => page.getByTestId(id);
  const mark = async (id, value) =>
    await expect(toggle(id)).toHaveAttribute("aria-checked", String(value));
  await goto("general");
  await button("System").click();
  await page.getByRole("menuitem", { name: /Simplified Chinese/ }).click();
  await page.reload();
  await expect(page.getByText("语言", { exact: true }).first()).toBeVisible();
  await shot("language");
  await button("简体中文").click();
  await page.getByRole("menuitem", { name: /^English/ }).click();
  await expect(page.getByText("Language", { exact: true }).first()).toBeVisible();
  console.log("PASS General Chinese language survives reload and switches back to English");
  if (process.platform === "win32") {
    await toggle("settings-host-section-voice").click();
    const unavailable = "This host lacks the local speech synthesis runtime";
    if (nativeTts) await expect(toggle("voice-voice-mode")).not.toContainText(unavailable);
    else await expect(toggle("voice-voice-mode")).toContainText(unavailable);
    await expect(toggle("voice-dictation")).not.toContainText(unavailable);
    await shot("voice");
    await toggle("voice-site-voiceMode.tts").click();
    const sheet = toggle("voice-provider-sheet");
    const warning = sheet.getByTestId("voice-local-tts-unavailable");
    if (nativeTts) {
      await expect(warning).toHaveCount(0);
      const download = sheet.getByTestId("voice-model-download-kokoro-int8-multi-lang-v1_1");
      await download.scrollIntoViewIfNeeded();
      await expect(download).toBeVisible();
    } else await expect(warning).toContainText(unavailable);
    await expect(sheet.getByTestId("voice-local-models")).toContainText("Kokoro");
    if (!nativeTts) await expect(sheet).not.toContainText("Recommended");
    await shot("tts");
    await sheet.getByText("Cancel", { exact: true }).click();
    await toggle("voice-site-voiceMode.stt").click();
    await expect(sheet.getByTestId("voice-local-models")).toBeVisible();
    await expect(sheet.getByTestId("voice-local-tts-unavailable")).toHaveCount(0);
    await sheet.getByText("Cancel", { exact: true }).click();
    console.log("PASS Windows Voice / Speaking runtime status without downloading", { nativeTts });
  }
  await goto("sidebar");
  const usage = "sidebar-nav-toggle-usage";
  await mark(usage, true);
  await toggle(usage).click();
  await mark(usage, false);
  await goto("notifications");
  const finished = "notifications-event-agentFinished-switch";
  const master = "notifications-master-switch";
  await mark(finished, false);
  await toggle(finished).click();
  await mark(finished, true);
  await toggle(master).click();
  await mark(master, false);
  await goto("shortcuts");
  await page.keyboard.press("Shift");
  const search = page.getByRole("textbox", { name: "Search shortcuts" });
  await search.fill("Cycle theme");
  const row = page.getByTestId(/^shortcut-row-/).filter({ hasText: "Cycle theme" });
  await expect(row).toContainText("Ctrl+Alt+T");
  const actions = button("Actions for Cycle theme");
  await actions.click();
  await page.getByTestId(/^shortcut-bind-/).click();
  await expect(row).toContainText("Press shortcut");
  await page.keyboard.press("Control+Alt+Shift+J");
  await row.getByRole("button", { name: "Done" }).click();
  await page.reload();
  await expect(row).toContainText(/Ctrl.*J/);
  await actions.click();
  await page.getByTestId(/^shortcut-reset-/).click();
  await expect(row).toContainText("Ctrl+Alt+T");
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(row).toBeVisible();
  await shot("narrow");
  await expect
    .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
    .toBeLessThanOrEqual(390);
  await page.setViewportSize({ width: 1440, height: 900 });
  console.log("PASS shortcuts search, rebind, reload, reset and narrow view");
  await goto("notifications");
  await mark(master, false);
  await toggle(master).click();
  await mark(finished, true);
  await shot("notifications");
  await toggle(finished).click();
  await mark(finished, false);
  await goto("sidebar");
  await mark(usage, false);
  await toggle(usage).click();
  await mark(usage, true);
  console.log("PASS persisted sidebar Usage and notification master/event preferences");
}
