import { once } from "node:events";
import { readdir, readFile, rename, unlink, writeFile } from "node:fs/promises";
import path from "node:path";
import { WebSocket, type RawData } from "ws";
import type { SessionOutboundMessage } from "@/protocol/messages";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { expect, test } from "../support/fixtures";
import { createMockIdleAgent, openSessions } from "../support/helpers/archive-tab";
import { openCommandCenter, closeCommandCenter } from "../support/helpers/command-center";
import { gotoAppShell } from "../support/helpers/app";
import { getE2EDaemonPort } from "../support/helpers/daemon-port";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { getServerId } from "../support/helpers/server-id";

async function createNamedWorkspacesSocket() {
  const socket = new WebSocket(`ws://127.0.0.1:${getE2EDaemonPort()}/ws`);
  await once(socket, "open");
  socket.send(
    JSON.stringify({
      type: "hello",
      clientId: "workspace-history-fixture",
      clientType: "browser",
      protocolVersion: 1,
    }),
  );
  return socket;
}

async function createNamedWorkspace(socket: WebSocket, title: string, requestId: string) {
  const response = new Promise<
    Extract<SessionOutboundMessage, { type: "workspace.create.response" }>["payload"]
  >((resolve, reject) => {
    const timeout = setTimeout(() => {
      socket.off("message", read);
      reject(new Error("Workspace creation did not answer"));
    }, 10_000);
    function read(data: RawData) {
      const frame = JSON.parse(data.toString()) as {
        type: string;
        message?: SessionOutboundMessage;
      };
      const message = frame.message;
      if (
        frame.type !== "session" ||
        message?.type !== "workspace.create.response" ||
        message.payload.requestId !== requestId
      )
        return;
      clearTimeout(timeout);
      socket.off("message", read);
      resolve(message.payload);
    }
    socket.on("message", read);
  });
  socket.send(
    JSON.stringify({
      type: "session",
      message: {
        type: "workspace.create.request",
        requestId,
        title,
        source: { kind: "managed_directory" },
      },
    }),
  );
  return response;
}

test.use({ e2eWorkerIsolation: "workspace-history" });

for (const [layout, viewport] of [
  ["desktop", { width: 1440, height: 900 }],
  ["compact", { width: 390, height: 844 }],
] as const) {
  test.describe(layout, () => {
    test.use({ viewport });

    test("pages duplicate archived workspace names and unarchives the original empty workspace", async ({
      page,
      e2eWorkerConnection,
    }, testInfo) => {
      test.setTimeout(90_000);
      const host = await connectToDaemon<DaemonConnection>({
        connectionIdPrefix: "workspace-history",
      });
      const createSocket = await createNamedWorkspacesSocket();
      const title = `Quarterly Planning ${layout}`;
      const ids: string[] = [];
      const directories: string[] = [];

      try {
        for (let index = 0; index < 22; index++) {
          const workspaceTitle = index === 21 ? "Unrelated fixture" : title;
          const { workspace, error } = await createNamedWorkspace(
            createSocket,
            workspaceTitle,
            `seed-${index}`,
          );
          if (!workspace) throw new Error(error ?? "Workspace creation failed");
          expect(workspace.name).toBe(workspaceTitle);
          ids.push(workspace.id);
          directories.push(workspace.workspaceDirectory);
          if (index === 20) {
            await createMockIdleAgent(e2eWorkerConnection, {
              cwd: workspace.workspaceDirectory,
              workspaceId: workspace.id,
              title: "Planning notes",
            });
          }
          expect((await host.workspaceGit.archiveWorkspace(workspace.id)).error).toBeNull();
        }

        const agentIds = async () =>
          (await host.agent.fetchAgentHistory()).entries.map(({ agent }) => agent.id);
        const agentsBefore = await agentIds();
        const activeIds = async () =>
          (await host.workspaceGit.fetchWorkspaces()).entries.map(({ id }) => id).sort();
        const workspacesBefore = await activeIds();
        const directoryRoot = path.dirname(directories[0]);
        const directoriesBefore = (await readdir(directoryRoot)).sort();
        expect(directoriesBefore).toContain(path.basename(directories[0]));
        expect(await readdir(directories[0])).toEqual([]);
        const serverId = getServerId();
        const row = (id: string) => page.getByTestId(`history-workspace-${serverId}-${id}`);
        const rows = () => page.getByTestId(/^history-workspace-srv_/);
        const more = page.getByRole("button", { name: "Load more", exact: true });

        const openHistory = async () => {
          if (layout === "compact") {
            await page.getByRole("button", { name: "Open menu", exact: true }).click();
          }
          await openSessions(page);
        };

        await gotoAppShell(page);
        if (layout === "desktop") {
          const panel = await openCommandCenter(page);
          const dialog = page.getByRole("dialog").filter({ has: panel });
          await panel.getByTestId("command-center-tab-archived").click();
          const input = panel.getByTestId("command-center-input");
          await input.fill("Unrelated fixture");
          await expect(
            panel.getByTestId("command-center-workspace-" + serverId + ":" + ids[21]),
          ).toBeVisible();
          await input.fill("zxqvnomatchfixture");
          await expect(panel.getByText("No matches", { exact: true })).toBeVisible();
          await expect(dialog).toHaveCSS("height", "560px");
          await expect(dialog).toHaveCSS("width", "640px");
          await expect(dialog).toHaveCSS("top", "48px");
          await closeCommandCenter(page);
        }
        await openHistory();
        const archiveView = page.getByRole("button", { name: "Archived workspaces", exact: true });
        await expect(archiveView).toBeVisible();
        await archiveView.click();
        await page.getByTestId("sessions-search-input").fill(title);

        const checkPages = async () => {
          await expect(row(ids[21])).toHaveCount(0);
          await expect(rows()).toHaveCount(20);
          await expect(row(ids[20])).toContainText("1 agent");
          await expect(row(ids[0])).toHaveCount(0);
          await more.click();
          await expect(rows()).toHaveCount(21);
          await expect(more).toHaveCount(0);
          for (const id of ids.slice(0, 21)) await expect(row(id)).toHaveCount(1);
          await expect(row(ids[0])).toContainText(directories[0]);
          await expect(row(ids[0])).toContainText("0 agents");
        };

        await checkPages();
        await page.reload();
        await page.getByRole("button", { name: "Archived workspaces", exact: true }).click();
        await page.getByTestId("sessions-search-input").fill(title);
        await checkPages();
        await row(ids[0]).scrollIntoViewIfNeeded();
        await page.screenshot({ path: testInfo.outputPath("history-last-page.png") });

        await row(ids[0]).click();
        const originalRoute = buildHostWorkspaceRoute(serverId, ids[0]);
        await expect(page).toHaveURL(new URL(`${originalRoute}?recover=1`, page.url()).href);
        const recovery = page.getByTestId("workspace-recovery-action");
        await expect(recovery).toHaveText("Unarchive");
        expect((await readdir(directoryRoot)).sort()).toEqual(directoriesBefore);
        expect(await activeIds()).toEqual(workspacesBefore);
        await page.screenshot({ path: testInfo.outputPath("original-workspace-recovery.png") });
        const backup = directories[0] + "-original";
        await rename(directories[0], backup);
        await writeFile(directories[0], "occupied", { flag: "wx" });
        try {
          await recovery.click();
          await expect(recovery).toHaveText("Retry");
          await expect(page.getByTestId("workspace-recovery-error")).toHaveText(
            "The managed workspace path is occupied.",
          );
          expect(await readFile(directories[0], "utf8")).toBe("occupied");
          expect(await activeIds()).toEqual(workspacesBefore);
        } finally {
          await unlink(directories[0]);
          await rename(backup, directories[0]);
        }
        await recovery.click();
        await expect(recovery).toHaveCount(0);
        await expect.poll(activeIds).toEqual([...workspacesBefore, ids[0]].sort());
        await expect(page).toHaveURL(new RegExp(`${buildHostWorkspaceRoute(serverId, ids[0])}$`));
        expect(await agentIds()).toEqual(agentsBefore);
        expect((await readdir(directoryRoot)).sort()).toEqual(directoriesBefore);
        expect(await readdir(directories[0])).toEqual([]);

        await openHistory();
        await page.getByRole("button", { name: "Archived workspaces", exact: true }).click();
        await page.getByTestId("sessions-search-input").fill(title);
        await expect(rows()).toHaveCount(20);
        await expect(row(ids[0])).toHaveCount(0);
        await expect(more).toHaveCount(0);
      } finally {
        createSocket.close();
        await host.close();
      }
    });
  });
}
