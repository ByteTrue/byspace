import { mkdtemp, readFile, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, test as base, type Page } from "../support/fixtures";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { gotoWorkspace, clickNewChat } from "../support/helpers/launcher";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";

// Prepared after implementation checkpoint 3e3a9b8780b0. Run only with separate
// browser authorization: the standard harness starts its own isolated daemon.
interface CodexPeer {
  home: string;
  capture: string;
  command: string[];
}

async function codexModelCount(
  connection: DaemonConnection,
  cwd: string,
): Promise<number | undefined> {
  const snapshot = await connection.getProvidersSnapshot({ cwd });
  return snapshot.entries.find((entry) => entry.provider === "codex")?.models?.length;
}

const test = base.extend<{}, { codexVersion: string; codexPeer: CodexPeer }>({
  codexVersion: ["0.156.0", { scope: "worker", option: true }],
  codexPeer: [
    // oxlint-disable-next-line no-empty-pattern -- Playwright requires destructuring for fixture dependency discovery.
    async ({}, provide) => {
      const command = [process.execPath, path.resolve("e2e/fixtures/native-controls.mjs"), "codex"];
      for (const arg of command) {
        if (!arg.trim()) throw new Error("Blank controlled peer argv");
      }
      for (const file of command.slice(0, 2)) {
        if (!path.isAbsolute(file) || !(await stat(file)).isFile()) {
          throw new Error(`Controlled peer requires an absolute file: ${file}`);
        }
      }
      const home = await mkdtemp(path.join(tmpdir(), "byspace-codex-tier-proof-"));
      const capture = path.join(home, "native-requests.jsonl");
      try {
        await writeFile(capture, "");
        if (!path.isAbsolute(capture) || !(await stat(capture)).isFile()) {
          throw new Error("Controlled capture file missing");
        }
        await provide({ home, capture, command });
      } finally {
        await rm(home, { recursive: true, force: true });
      }
    },
    { scope: "worker" },
  ],
  e2eDaemonConfig: [
    async ({ codexPeer, codexVersion, e2eForkProviders }, provide) => {
      expect(e2eForkProviders).toEqual([]);
      await provide({
        version: 1,
        agents: {
          providers: {
            codex: {
              enabled: true,
              command: codexPeer.command,
              env: {
                CODEX_HOME: codexPeer.home,
                CODEX_CONTROL_VERSION: codexVersion,
                CODEX_CONTROL_CAPTURE: codexPeer.capture,
              },
            },
          },
        },
      });
    },
    { scope: "worker" },
  ],
  e2eDaemonEnvironment: [
    async ({ codexPeer }, provide) => {
      await provide({
        HOME: codexPeer.home,
        USERPROFILE: codexPeer.home,
        CODEX_HOME: codexPeer.home,
        CODEX_COMMAND: "",
      });
    },
    { scope: "worker" },
  ],
});

test.use({ viewport: { width: 1280, height: 900 } });

async function selectModel(page: Page, model: string, draft = false) {
  await page.getByTestId("combined-model-selector").filter({ visible: true }).click();
  if (draft) await page.getByTestId("model-provider-codex").click();
  await page.getByTestId(`model-row-codex-${model}`).click();
  await expect(page.getByTestId("combined-model-selector").filter({ visible: true })).toContainText(
    model,
  );
}

async function selectSpeed(page: Page, speed: string) {
  await page.getByTestId("agent-feature-service_tier").filter({ visible: true }).click();
  await page.getByRole("option", { name: speed, exact: true }).click();
}

async function sendPrompt(page: Page, prompt: string, reply: string) {
  const composer = page
    .getByRole("textbox", { name: "Message agent...", exact: true })
    .filter({ visible: true });
  await composer.fill(prompt);
  await composer.press("Enter");
  await expect(page.getByText(reply, { exact: true })).toBeVisible();
}

for (const version of ["0.155.0", "0.156.0"]) {
  test.describe(`Codex ${version} native Speed picker`, () => {
    test.use({ codexVersion: version });
    test("retains supported Fast, persists Normal, gates Flex and restores controls", async ({
      page,
      codexPeer,
    }, testInfo) => {
      const workspace = await seedWorkspace({ repoPrefix: "codex-tier-proof-" });
      const connection = await connectToDaemon<DaemonConnection>({
        connectionIdPrefix: "codex-tier-proof",
      });
      try {
        await connection.refreshProvidersSnapshot({
          cwd: workspace.repoPath,
          providers: ["codex"],
        });
        await expect.poll(() => codexModelCount(connection, workspace.repoPath)).toBe(3);
        await gotoWorkspace(page, workspace.workspaceId);
        await clickNewChat(page);
        await waitForDraftComposer(page);
        await selectModel(page, "native-a", true);
        await selectSpeed(page, "Fast");
        await page.getByTestId("agent-feature-plan_mode").filter({ visible: true }).click();
        await page.screenshot({ path: testInfo.outputPath("draft-fast-plan.png") });
        await submitDraftAgent(page, "Check native Fast and Plan");
        await expect(
          page.getByText(
            "Native codex: model=native-a; effort=low; speed=priority; plan=plan; turn=1",
            {
              exact: true,
            },
          ),
        ).toBeVisible();
        await selectModel(page, "native-b");
        await sendPrompt(
          page,
          "Keep supported Fast",
          "Native codex: model=native-b; effort=low; speed=priority; plan=plan; turn=2",
        );
        await selectModel(page, "native-slow");
        // Older peers offer no Speed control on this model. New peers still offer Flex,
        // but the unsupported Fast selection must be Normal, not silently Flex.
        if (version === "0.156.0") {
          await page.getByTestId("agent-feature-service_tier").filter({ visible: true }).click();
          await expect(page.getByRole("option", { name: "Normal", exact: true })).toHaveAttribute(
            "aria-selected",
            "true",
          );
          await expect(page.getByRole("option", { name: "Fast", exact: true })).toHaveCount(0);
          await expect(page.getByRole("option", { name: "Flex", exact: true })).toBeVisible();
          await page.screenshot({ path: testInfo.outputPath("unsupported-fast-is-normal.png") });
          await page.getByRole("option", { name: "Flex", exact: true }).click();
        } else {
          await expect(
            page.getByTestId("agent-feature-service_tier").filter({ visible: true }),
          ).toHaveCount(0);
        }
        const slowSpeed = version === "0.156.0" ? "flex" : "default";
        await sendPrompt(
          page,
          "Check unsupported-model speed",
          `Native codex: model=native-slow; effort=low; speed=${slowSpeed}; plan=plan; turn=3`,
        );
        await selectModel(page, "native-a");
        await selectSpeed(page, "Normal");
        await page.getByTestId("agent-feature-plan_mode").filter({ visible: true }).click();
        await page.reload();
        await sendPrompt(
          page,
          "Check reloaded explicit Normal",
          "Native codex: model=native-a; effort=low; speed=default; plan=default; turn=4",
        );
        await page.screenshot({ path: testInfo.outputPath("reloaded-normal.png") });
        const wire = await readFile(codexPeer.capture, "utf8");
        expect(
          wire.split("\n").filter((line) => line.includes('"method":"thread/start"')),
        ).toHaveLength(1);
        await testInfo.attach("native-wire", { body: wire, contentType: "application/x-ndjson" });
      } finally {
        await connection.close();
        await workspace.cleanup();
      }
    });
  });
}
