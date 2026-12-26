import { z } from "zod";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { test as workerTest, expect, type Page } from "../support/fixtures";
import {
  createCodexIdentityFixture,
  readCodexIdentityRequests,
  syntheticCodexKey,
  type CodexIdentityFixture,
  type CodexIdentityPeer,
} from "../support/helpers/codex-identity-fixture";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { openModelPicker } from "../support/helpers/agent-profiles";
import { clickNewChat, gotoWorkspace } from "../support/helpers/launcher";
import {
  submitDraftAgent,
  waitForDraftComposer,
} from "../support/helpers/command-center-agent-controls";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { ImportSessionFlow } from "../support/helpers/import-session";

const test = workerTest.extend<{}, { codexIdentity: CodexIdentityFixture }>({
  codexIdentity: [
    async ({ e2eForkProviders }, provide) => {
      if (e2eForkProviders.length !== 0)
        throw new Error("Codex identity fixtures cannot fork provider state");
      const fixture = createCodexIdentityFixture();
      try {
        await provide(fixture);
      } finally {
        fixture.close();
      }
    },
    { scope: "worker" },
  ],
  e2eDaemonConfig: async ({ codexIdentity }, provide) => {
    await provide(codexIdentity.config);
  },
  e2eDaemonEnvironment: async ({ codexIdentity }, provide) => {
    await provide(codexIdentity.environment);
  },
});

const nativeThreadSchema = z.object({
  modelProvider: z.string(),
  model: z.string().optional(),
  config: z
    .object({
      model_provider: z.string(),
      model_providers: z.record(z.string(), z.record(z.string(), z.unknown())),
    })
    .passthrough(),
});

function expectNativeIdentity(peer: CodexIdentityPeer, method: string): void {
  const requests = readCodexIdentityRequests(peer.capture);
  const request = requests.findLast((entry) => entry.method === method);
  if (!request) throw new Error(`Missing ${method} for ${peer.id}`);
  const params = nativeThreadSchema.parse(request.params);
  expect(params.modelProvider).toBe(`byspace:${peer.id}`);
  expect(params.config.model_provider).toBe(`byspace:${peer.id}`);
  const expected: Record<string, unknown> = {
    name: peer.label,
    base_url: "https://gateway.invalid/v1",
    wire_api: "responses",
  };
  if (peer.keyed) {
    expected.env_key = "OPENAI_API_KEY";
    expected.requires_openai_auth = false;
  }
  expect(params.config.model_providers[`byspace:${peer.id}`]).toEqual(expected);
  expect(JSON.stringify(requests)).not.toContain(syntheticCodexKey);
}

async function openSettingsThenSelectModel(page: Page, peer: CodexIdentityPeer): Promise<void> {
  await openModelPicker(page);
  await page.getByTestId(`model-provider-${peer.id}`).click();
  await page.getByTestId(`selector-header-settings-${peer.id}`).click();
  const settings = page.getByTestId("provider-detail-sheet");
  await expect(settings).toBeVisible();
  await expect(settings.getByTestId("provider-models")).toContainText("Fixture Two");
  await settings.getByRole("button", { name: "Close", exact: true }).click();
  await page.getByTestId(`model-row-${peer.id}-fixture/model-two`).click();
}

test("Settings models launch keyed and keyless derived Codex with distinct native identities", async ({
  page,
  codexIdentity,
}, testInfo) => {
  const workspace = await seedWorkspace({ repoPrefix: "codex-identity-launch-", git: false });
  const connection = await connectToDaemon<
    Pick<DaemonConnection, "connect" | "getDaemonConfig" | "patchDaemonConfig" | "close">
  >({ connectionIdPrefix: "codex-identity-config" });
  try {
    const before = (await connection.getDaemonConfig()).config.providers;
    if (!before) throw new Error("Missing configured providers");
    await connection.patchDaemonConfig({ providers: before });
    expect((await connection.getDaemonConfig()).config.providers).toEqual(before);
    await gotoWorkspace(page, workspace.workspaceId);
    for (const peer of codexIdentity.peers) {
      await clickNewChat(page);
      await waitForDraftComposer(page);
      await openSettingsThenSelectModel(page, peer);
      await page.screenshot({ path: testInfo.outputPath(`${peer.id}-model-selection.png`) });
      await submitDraftAgent(page, `Launch ${peer.label} through its configured endpoint`);
      await expect(
        page
          .getByText("Controlled Codex identity peer completed the turn.", { exact: true })
          .last(),
      ).toBeVisible();
      expectNativeIdentity(peer, "thread/start");
      const native = readCodexIdentityRequests(peer.capture).findLast(
        (entry) => entry.method === "thread/start",
      );
      expect(native?.params.model).toBe("fixture/model-two");
      await page.reload();
      await expect(
        page
          .getByText("Controlled Codex identity peer completed the turn.", { exact: true })
          .last(),
      ).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath(`${peer.id}-launched.png`) });
    }
    const agents = (await workspace.connection.agent.fetchAgents()).entries.map(
      (entry) => entry.agent,
    );
    for (const peer of codexIdentity.peers) {
      expect(agents).toContainEqual(
        expect.objectContaining({ provider: peer.id, model: "fixture/model-two" }),
      );
    }
    expect(JSON.stringify(agents)).not.toContain(syntheticCodexKey);
    expect((await connection.getDaemonConfig()).config.providers).toEqual(before);
  } finally {
    await connection.close();
    await workspace.cleanup();
  }
});

test("Import separates derived Codex namespaces and rejects manual cross-instance resume", async ({
  page,
  codexIdentity,
}, testInfo) => {
  const workspace = await seedWorkspace({ repoPrefix: "codex-identity-import-", git: false });
  const flow = new ImportSessionFlow(page);
  const [local, keyed] = codexIdentity.peers;
  if (!local || !keyed) throw new Error("Both fixture providers are required");
  try {
    await flow.openWorkspace(workspace.workspaceId, { width: 1280, height: 800 });
    await flow.openFromWorkspaceHeader();
    for (const peer of codexIdentity.peers) {
      await expect(
        page.getByTestId(`import-session-session-${peer.id}-${peer.id}-history`),
      ).toBeVisible();
    }
    await expect(
      page.getByTestId(`import-session-session-${keyed.id}-${local.id}-history`),
    ).toHaveCount(0);
    await expect(
      page.getByTestId(`import-session-session-${local.id}-${keyed.id}-history`),
    ).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("codex-instance-separated-list.png") });
    await page.getByTestId("import-session-manual-provider-trigger").click();
    await page.getByTestId(`import-session-manual-provider-${keyed.id}`).click();
    await page.getByTestId("import-session-manual-handle").fill(`${local.id}-history`);
    await page.getByTestId("import-session-manual-submit").click();
    await expect(page.getByText(/different provider instance/)).toBeVisible();
    expect((await workspace.connection.agent.fetchAgents()).entries).toHaveLength(0);
    await flow.close();
    for (const peer of codexIdentity.peers) {
      await flow.openFromWorkspaceHeader();
      const row = page.getByTestId(`import-session-session-${peer.id}-${peer.id}-history`);
      await expect(row).toBeVisible();
      await row.click();
      await expect(page.getByTestId("import-session-sheet")).toHaveCount(0);
      const transcript = page.getByTestId("user-message").filter({ visible: true });
      await expect(transcript).toHaveCount(1);
      await expect(transcript).toContainText("Fixture history");
      expectNativeIdentity(peer, "thread/resume");
      await page.reload();
      const reloadedTranscript = page.getByTestId("user-message").filter({ visible: true });
      await expect(reloadedTranscript).toHaveCount(1);
      await expect(reloadedTranscript).toContainText("Fixture history");
      await page.screenshot({ path: testInfo.outputPath(`${peer.id}-native-resume.png`) });
      await testInfo.attach(`${peer.id}-native-requests`, {
        body: JSON.stringify(readCodexIdentityRequests(peer.capture)),
        contentType: "application/json",
      });
    }
    await flow.openFromWorkspaceHeader();
    for (const peer of codexIdentity.peers) {
      await expect(
        page.getByTestId(`import-session-session-${peer.id}-${peer.id}-history`),
      ).toHaveCount(0);
    }
    await flow.close();
  } finally {
    await workspace.cleanup();
  }
});
