import { readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import {
  openAddProviderArea,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { getServerId } from "../support/helpers/server-id";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import { seedWorkspace } from "../support/helpers/seed-connection";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";
import {
  chooseQuestionOption,
  submitQuestionAnswers,
  waitForQuestionPrompt,
} from "../support/helpers/questions";

test.use({ actionTimeout: 15_000 });

test.afterEach(async () => {
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "omp-timeline-cleanup",
  });
  try {
    await connection.patchDaemonConfig({ removeProviders: ["omp"] });
  } finally {
    await connection.close();
  }
});

async function addOMP(page: Page): Promise<void> {
  let bound = false;
  await page.routeWebSocket(daemonWsRoutePattern(), (socket) => {
    const daemon = socket.connectToServer();
    socket.onMessage((raw) => {
      const envelope = JSON.parse(raw.toString());
      const preset = envelope.message?.config?.providers?.omp;
      if (envelope.message?.type === "set_daemon_config_request" && preset) {
        expect(preset.command).toEqual(["omp", "--mode", "rpc-ui"]);
        // Replace only the executable; preserve and exercise the real catalog argv.
        preset.command = [
          process.execPath,
          path.resolve("e2e/fixtures/omp-timeline.mjs"),
          ...preset.command.slice(1),
        ];
        bound = true;
        daemon.send(JSON.stringify(envelope));
      } else {
        daemon.send(raw);
      }
    });
    daemon.onMessage((raw) => socket.send(raw));
  });
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  await openAddProviderArea(page);
  await page.getByRole("textbox", { name: "Search providers" }).fill("Oh My Pi");
  await page.getByRole("button", { name: "Add Oh My Pi", exact: true }).click();
  await expect.poll(() => bound).toBe(true);
  await expect(page.getByRole("button", { name: "Remove Oh My Pi", exact: true })).toBeVisible({
    timeout: 30_000,
  });
}

test("OMP native JSONL questions, interruption and failed-turn retry reach the browser", async ({
  page,
}, testInfo) => {
  test.setTimeout(150_000);
  await addOMP(page);
  const workspace = await seedWorkspace({ repoPrefix: "omp-timeline-" });
  try {
    await gotoWorkspace(page, workspace.workspaceId);
    await clickNewChat(page);
    await waitForDraftComposer(page);
    await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
    await page.getByTestId("model-provider-omp").click();
    await page.getByTestId("model-row-omp-fixture/timeline").click();
    await submitDraftAgent(page, "question");
    await expect(page.getByText("OMP streamed before question", { exact: true })).toBeVisible();
    await waitForQuestionPrompt(page);
    await page.screenshot({ path: testInfo.outputPath("omp-question.png") });
    await chooseQuestionOption(page, "Safe route");
    await submitQuestionAnswers(page);
    await expect(page.getByText("OMP peer received Safe route", { exact: true })).toBeVisible();
    const argv: string[] = JSON.parse(
      await readFile(path.join(workspace.repoPath, "omp-argv.json"), "utf8"),
    );
    const modeIndex = argv.indexOf("--mode");
    expect(modeIndex).toBeGreaterThanOrEqual(0);
    expect(argv.slice(modeIndex, modeIndex + 2)).toEqual(["--mode", "rpc-ui"]);
    expect(argv.filter((arg) => arg === "--mode")).toHaveLength(1);
    const requests = (await readFile(path.join(workspace.repoPath, "omp-peer.jsonl"), "utf8"))
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line));
    expect(requests.filter((request) => request.type === "extension_ui_response")).toEqual([
      { type: "extension_ui_response", id: "omp-question", value: "Safe route" },
    ]);
    await page.reload();
    await expect(page.getByText("OMP streamed before question", { exact: true })).toHaveCount(1);
    await expect(page.getByText("OMP peer received Safe route", { exact: true })).toHaveCount(1);
    const composer = page
      .getByRole("textbox", { name: "Message agent...", exact: true })
      .filter({ visible: true });
    await composer.fill("interrupt");
    await composer.press("Enter");
    await expect(page.getByText("OMP waiting for interruption", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Stop agent", exact: true }).click();
    await expect(page.getByRole("button", { name: "Stop agent", exact: true })).toHaveCount(0);
    await composer.fill("fail");
    await composer.press("Enter");
    await expect(page.getByText(/OMP fixture refused this turn/).first()).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("omp-failure.png") });
    await composer.fill("recover");
    await composer.press("Enter");
    await expect(page.getByText("OMP recovered successfully", { exact: true })).toBeVisible();
    const finalRequests = (await readFile(path.join(workspace.repoPath, "omp-peer.jsonl"), "utf8"))
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line));
    expect(finalRequests.filter((request) => request.type === "abort")).toHaveLength(1);
    await writeFile(
      testInfo.outputPath("omp-peer.json"),
      JSON.stringify({ argv, requests: finalRequests }, null, 2),
    );
    await page.screenshot({ path: testInfo.outputPath("omp-recovered.png") });
  } finally {
    await workspace.cleanup();
  }
});
