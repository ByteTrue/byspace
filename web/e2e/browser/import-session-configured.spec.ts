import { mkdtempSync } from "node:fs";
import { mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { expect, test } from "../support/fixtures";
import { ImportSessionFlow } from "../support/helpers/import-session";
import { seedWorkspace } from "../support/helpers/seed-connection";

const root = mkdtempSync(path.join(tmpdir(), "byspace-configured-import-"));
const piRoot = path.join(root, "pi");
const history = path.join(root, "selected-history");
const piFile = path.join(history, "native-pi.jsonl");
const peer = path.resolve(import.meta.dirname, "../fixtures/fake-pi-rpc.mjs");
const derived = "work-pi";
const optIn = "work-omp";
const unavailable = "missing-import-client";

test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        claude: { enabled: false },
        codex: { enabled: false },
        opencode: { enabled: false },
        pi: { enabled: false },
        mock: { enabled: false },
        [derived]: {
          extends: "pi",
          label: "Work Pi history",
          command: [process.execPath, peer],
          env: { PI_CODING_AGENT_DIR: piRoot },
        },
        [optIn]: {
          extends: "omp",
          label: "Optional OMP history",
          command: [path.join(root, "no-omp-binary")],
          env: { OMP_HOME: path.join(root, "omp") },
        },
        [unavailable]: {
          extends: "acp",
          label: "Unavailable history",
          command: [path.join(root, "no-acp-binary")],
        },
      },
    },
  },
  e2eDaemonEnvironment: {
    HOME: root,
    USERPROFILE: root,
    CLAUDE_CONFIG_DIR: path.join(root, "unused-claude"),
    PI_CODING_AGENT_DIR: path.join(root, "unused-pi"),
    PI_CODING_AGENT_SESSION_DIR: "",
    OPENCODE_SERVER_URL: "",
    OPENCODE_SERVER_PASSWORD: "",
    OMP_HOME: path.join(root, "unused-omp"),
  },
});

test.afterAll(async () => {
  await rm(root, { recursive: true, force: true });
});

test("Import Session uses configured history, keeps native identity, and reports an unavailable client", async ({
  page,
}, testInfo) => {
  const workspace = await seedWorkspace({ repoPrefix: "configured-import-", git: false });
  try {
    await mkdir(piRoot, { recursive: true });
    await mkdir(history, { recursive: true });
    await writeFile(path.join(piRoot, "settings.json"), JSON.stringify({ sessionDir: history }));
    await writeFile(
      piFile,
      [
        {
          type: "session",
          version: 3,
          id: "native-pi",
          cwd: workspace.repoPath,
          timestamp: "2026-02-03T04:05:06Z",
        },
        { type: "session_info", id: "title", name: "Configured Pi history" },
        {
          type: "message",
          id: "u1",
          message: {
            role: "user",
            content: [{ type: "text", text: "Only the selected Pi history" }],
          },
        },
        {
          type: "message",
          id: "a1",
          parentId: "u1",
          message: {
            role: "assistant",
            content: [{ type: "text", text: "Restored from the configured profile" }],
          },
        },
      ]
        .map((row) => JSON.stringify(row))
        .join("\n") + "\n",
    );
    const ompDir = path.join(root, "omp", "agent", "sessions", "project");
    const ompFile = path.join(ompDir, "opt-in.jsonl");
    await mkdir(ompDir, { recursive: true });
    await writeFile(
      ompFile,
      [
        {
          type: "session",
          version: 3,
          id: "native-opt-in",
          cwd: workspace.repoPath,
          title: "Optional OMP session",
        },
        { type: "message", message: { role: "user", content: "Optional provider history" } },
      ]
        .map((row) => JSON.stringify(row))
        .join("\n") + "\n",
    );
    const flow = new ImportSessionFlow(page);
    await flow.openWorkspace(workspace.workspaceId, { width: 1280, height: 800 });
    await flow.openFromWorkspaceHeader();
    const row = page.getByTestId(`import-session-session-${derived}-${piFile}`);
    await expect(row).toBeVisible();
    await expect(row).toContainText("Only the selected Pi history");
    await expect(page.getByTestId(`import-session-session-${optIn}-${ompFile}`)).toBeVisible();
    await flow.expectProviderError("Unavailable history");
    await flow.retryProvider(unavailable, "Unavailable history");
    await page.screenshot({
      path: testInfo.outputPath("configured-import-list.png"),
      fullPage: true,
    });
    await row.click();
    await expect(page.getByTestId("import-session-sheet")).toHaveCount(0, { timeout: 30000 });
    await flow.expectTranscript(
      "Only the selected Pi history",
      "Restored from the configured profile",
    );
    const agents = await workspace.connection.agent.fetchAgents();
    expect(agents.entries.map((entry) => entry.agent.provider)).toEqual([derived]);
    await page.reload();
    await flow.expectTranscript(
      "Only the selected Pi history",
      "Restored from the configured profile",
    );
    await page.screenshot({
      path: testInfo.outputPath("configured-import-restored.png"),
      fullPage: true,
    });
    await flow.openFromWorkspaceHeader();
    await expect(page.getByTestId(`import-session-session-${optIn}-${ompFile}`)).toBeVisible();
    await expect(row).toHaveCount(0);
    // Manual import of the same native handle must not create a second profile row.
    await page.getByTestId("import-session-manual-provider-trigger").click();
    await page.getByTestId(`import-session-manual-provider-${derived}`).click();
    await page.getByTestId("import-session-manual-handle").fill(piFile);
    await page.getByTestId("import-session-manual-submit").click();
    await expect(page.getByText(/already imported/i)).toBeVisible();
    expect(
      (await workspace.connection.agent.fetchAgents()).entries.map((entry) => entry.agent.provider),
    ).toEqual([derived]);
    await page.screenshot({
      path: testInfo.outputPath("configured-import-duplicate.png"),
      fullPage: true,
    });
  } finally {
    await workspace.cleanup();
  }
});
