import { expect, test, type Page } from "../fixtures";
import { readFile } from "node:fs/promises";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { gotoAppShell } from "./app";
import { scrollTimelineToOldestLoadedEdge } from "./timeline-pagination";
import {
  addProjectViaDaemon,
  archiveLocalWorkspaceFromDaemon,
  archiveWorkspaceFromDaemon,
  connectNewWorkspaceDaemonConnection,
  countWorkspaceAgents,
  countWorkspaceTerminals,
  delayBrowserWorkspaceCreatedResponse,
  expectNewWorkspaceDraft,
  fillNewWorkspaceDraft,
  openGlobalNewWorkspaceComposer,
  openNewWorkspaceComposer,
  openProjectViaDaemon,
  selectNewWorkspaceProject,
  selectWorkspaceIsolation,
  submitNewWorkspaceEmpty,
  submitNewWorkspacePrompt,
  waitForCreatedWorkspace,
} from "./new-workspace";
import { createTempGitRepo } from "./workspace";
import { expectAppRoute } from "./route-assertions";
import { getServerId } from "./server-id";
import {
  expectTerminalOutputContains,
  expectWorkspaceOpensWithTerminalTab,
  fillTerminalPrompt,
  seedTerminalProfiles,
  selectLaunchOption,
  submitTerminalLaunch,
  type TerminalProfile,
} from "./new-workspace-launch";
import { switchWorkspaceViaSidebar, waitForSidebarHydration } from "./workspace-ui";
import { dropFileOnComposer, expectAttachmentPill } from "./composer";

const PROMPT = "Hello from the navigation guard";
const NEXT_PROMPT = "Keep this newer draft";
const CONTEXT = {
  name: "context.json",
  mimeType: "application/json",
  buffer: Buffer.from('{"preserve":"attachment"}'),
};
// Runs Node instead of `/bin/sh`, which does not exist on Windows (issue 078).
// `argv[1]` is the prompt slot: with `-e`, argv is [node, ...args], and the
// sentinel arg is dropped when empty. The timer replaces `sleep 120`.
const PROFILE: TerminalProfile = {
  id: "e2e-nav-guard-echo",
  name: "Nav Guard Echo",
  command: process.execPath,
  args: [
    "-e",
    'console.log("captured:", process.argv[1]); setTimeout(() => {}, 120_000);',
    "{{{prompt}}}",
  ],
};

export async function verifyDelayedWorkspaceCreation(
  page: Page,
  launch: "chat" | "terminal" | "empty",
  destination: "leave" | "stay" | "new-draft",
  isolation: "local" | "worktree" = "local",
): Promise<void> {
  const connection = await connectNewWorkspaceDaemonConnection();
  const repo = await createTempGitRepo("workspace-focus-");
  const localTargetRepo =
    isolation === "local" ? await createTempGitRepo("workspace-focus-local-") : null;
  const profileSeed = await seedTerminalProfiles([PROFILE]);
  const delay = await delayBrowserWorkspaceCreatedResponse(page);
  const serverId = getServerId();
  let localWorkspaceId: string | undefined;
  let createdId: string | undefined;
  let createdDirectory: string | undefined;
  let newDraftRoute = "";

  try {
    const project = await openProjectViaDaemon(connection, repo.path);
    localWorkspaceId = project.workspaceId;
    const localTargetProject = localTargetRepo
      ? await addProjectViaDaemon(connection, localTargetRepo.path)
      : null;
    const knownIds = new Set((await connection.fetchWorkspaces()).entries.map((entry) => entry.id));
    await gotoAppShell(page);
    await waitForSidebarHydration(page);
    await switchWorkspaceViaSidebar({ page, serverId, workspaceId: project.workspaceId });

    await test.step("Submit workspace creation with the requested content", async () => {
      if (localTargetProject) {
        await openGlobalNewWorkspaceComposer(page);
        await selectNewWorkspaceProject(page, localTargetProject);
      } else {
        await openNewWorkspaceComposer(page, project);
      }
      await selectWorkspaceIsolation(page, isolation);
      if (launch === "chat") {
        await dropFileOnComposer(page, CONTEXT);
        await expectAttachmentPill(page, "composer-file-attachment-pill");
        await submitNewWorkspacePrompt(page, PROMPT);
      } else if (launch === "terminal") {
        await selectLaunchOption(page, PROFILE.id);
        await fillTerminalPrompt(page, PROMPT);
        await submitTerminalLaunch(page);
      } else {
        await submitNewWorkspaceEmpty(page);
      }
      await delay.waitForCreateRequest();
    });

    await test.step("Choose where to work while the creation response is held", async () => {
      if (destination !== "stay") {
        await switchWorkspaceViaSidebar({ page, serverId, workspaceId: project.workspaceId });
      }
      if (destination === "new-draft") {
        await openNewWorkspaceComposer(page, project);
        await fillNewWorkspaceDraft(page, NEXT_PROMPT);
        const url = new URL(page.url());
        newDraftRoute = url.pathname + url.search;
      }
      // Recording pacing only; the response is held deterministically above.
      if (process.env.E2E_RECORD_VIDEO === "1") {
        await page.mouse.move(1100, 80);
        await page.waitForTimeout(1500);
      }
      delay.release();
    });

    const created = await waitForCreatedWorkspace(connection, knownIds);
    createdId = created.id;
    createdDirectory = created.workspaceDirectory;
    expect(created.workspaceKind).toBe(isolation === "worktree" ? "worktree" : "local_checkout");
    await test.step("Completion creates exactly the requested resource and preserves focus", async () => {
      await expect
        .poll(() => countWorkspaceAgents(connection, created.id))
        .toBe(launch === "chat" ? 1 : 0);
      await expect
        .poll(() => countWorkspaceTerminals(connection, created.id))
        .toBe(launch === "terminal" ? 1 : 0);
      // A negative navigation assertion needs an observation window after completion.
      await page.waitForTimeout(5000);
      const expectedRoute =
        destination === "new-draft"
          ? newDraftRoute
          : buildHostWorkspaceRoute(
              serverId,
              destination === "stay" ? created.id : project.workspaceId,
            );
      await expectAppRoute(page, expectedRoute);
      if (destination === "new-draft") await expectNewWorkspaceDraft(page, NEXT_PROMPT);
      if (launch === "chat") {
        expect(delay.agentRequests).toHaveLength(1);
        const upload = delay.agentRequests[0]?.attachments?.find(
          (item) => item.type === "uploaded_file",
        );
        if (!upload) throw new Error("The create request did not contain the submitted file");
        expect(await readFile(upload.path)).toEqual(CONTEXT.buffer);
        expect(delay.agentRequests[0]).toMatchObject({
          workspaceId: created.id,
          initialPrompt: PROMPT,
          config: {
            provider: "mock",
            model: "ten-second-stream",
            modeId: "load-test",
            thinkingOptionId: "low",
            // The daemon reports the cwd in normalized (forward-slash) form, so a raw
            // Windows path would not match on the backslash side. Compare separators
            // insensitively; the value itself is already asserted by the equality.
            cwd: created.workspaceDirectory.replaceAll("\\", "/"),
          },
          attachments: [
            expect.objectContaining({
              fileName: CONTEXT.name,
              mimeType: CONTEXT.mimeType,
              size: CONTEXT.buffer.length,
            }),
          ],
        });
      }
    });

    await test.step("Visit the new workspace and return without submitting a second draft", async () => {
      await switchWorkspaceViaSidebar({ page, serverId, workspaceId: created.id });
      if (launch === "chat") {
        await scrollTimelineToOldestLoadedEdge(page);
        await expect(page.getByText(PROMPT, { exact: true }).first()).toBeVisible();
      } else if (launch === "terminal") {
        await expectWorkspaceOpensWithTerminalTab(page);
        await expectTerminalOutputContains(page, `captured: ${PROMPT}`);
      }
      await switchWorkspaceViaSidebar({ page, serverId, workspaceId: project.workspaceId });
      await switchWorkspaceViaSidebar({ page, serverId, workspaceId: created.id });
      await expect
        .poll(() => countWorkspaceAgents(connection, created.id))
        .toBe(launch === "chat" ? 1 : 0);
      await expect
        .poll(() => countWorkspaceTerminals(connection, created.id))
        .toBe(launch === "terminal" ? 1 : 0);
      if (launch === "chat") {
        expect(delay.agentRequests).toHaveLength(1);
        await openNewWorkspaceComposer(page, project);
        await expectNewWorkspaceDraft(page, destination === "new-draft" ? NEXT_PROMPT : "");
      }
      if (process.env.E2E_RECORD_VIDEO === "1") {
        await page.mouse.move(1100, 80);
        await page.waitForTimeout(1500);
      }
    });
  } catch (error) {
    await page.screenshot({ path: test.info().outputPath("before-cleanup.png") });
    console.error(error);
    throw error;
  } finally {
    delay.release();
    if (isolation === "worktree" && createdDirectory) {
      await archiveWorkspaceFromDaemon(connection, createdDirectory).catch(() => undefined);
    } else if (createdId) {
      await archiveLocalWorkspaceFromDaemon(connection, createdId).catch(() => undefined);
    }
    if (localWorkspaceId) {
      await archiveLocalWorkspaceFromDaemon(connection, localWorkspaceId).catch(() => undefined);
    }
    await profileSeed.restore();
    await connection.close();
    await repo.cleanup();
    if (localTargetRepo) await localTargetRepo.cleanup();
  }
}
