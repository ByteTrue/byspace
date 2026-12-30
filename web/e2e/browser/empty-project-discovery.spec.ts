import { addConnectedHostAndReload, waitForConnectedHost } from "../support/helpers/hosts";
import { configureWorkerProviders } from "../support/helpers/worker-provider-config";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { connectSeedConnection } from "../support/helpers/seed-connection";
import { mkdtempSync } from "node:fs";
import { mkdir, rm, writeFile, utimes } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { test, expect } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  addProjectFlowHostTrigger,
  addProjectFlowInput,
  expectAddProjectTab,
} from "../support/helpers/add-project-flow";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";

const home = mkdtempSync(path.join(tmpdir(), "byspace-recent-"));
const history = path.join(home, "history");
test.use({
  e2eDaemonEnvironment: {
    HOME: home,
    USERPROFILE: home,
    PI_CODING_AGENT_DIR: path.join(home, "pi"),
  },
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        pi: {
          enabled: true,
          options: { sessionDir: history },
          command: [path.join(home, "unused-pi")],
        },
        unavailable: {
          extends: "acp",
          label: "Unavailable",
          command: [path.join(home, "missing-client")],
        },
      },
    },
  },
});
test.afterAll(async () => {
  await rm(home, { recursive: true, force: true });
});

async function seedFolder(name: string, age: number) {
  const cwd = path.join(home, name);
  await mkdir(cwd, { recursive: true });
  await mkdir(history, { recursive: true });
  for (let i = 0; i < 3; i++) {
    const id = name + "-" + i;
    const when = new Date(Date.now() - (age + i) * 60000);
    const file = path.join(history, id + ".jsonl");
    const header = { type: "session", version: 3, id, cwd, timestamp: when.toISOString() };
    const msg = {
      type: "message",
      id: "u1",
      timestamp: when.toISOString(),
      message: { role: "user", content: [{ type: "text", text: "sample" }] },
    };
    await writeFile(file, [header, msg].map((item) => JSON.stringify(item)).join("\n") + "\n");
    await utimes(file, when, when);
  }
  return cwd;
}

// The retired Open Project tile screen hosted this BySpace-only bulk review. The entry route
// redirects to the canonical composer; keep the old behavior tests pending a product decision
// on a future discovery surface. Ordinary Add Project remains available in the composer.
test.fixme("review recent folders on an empty Host and retry just the missing one", async ({
  page,
  e2eWorkerConnection,
}) => {
  const first = await seedFolder("first-recent", 1);
  const missing = await seedFolder("missing-recent", 6);
  const later = await seedFolder("later-recent", 11);
  await seedFolder("slow-recent", 16);
  const requests: string[] = [];
  let delayed = true;
  let showLate = () => {};
  let resumeAdd = () => {};
  await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
    const server = browser.connectToServer();
    // Hold one genuine result until the keyboard submission has started.
    server.onMessage((data) => {
      if (delayed && typeof data === "string" && data.includes("project.discover.response")) {
        const frame = JSON.parse(data);
        const payload = frame.message.payload;
        if (!payload.done) return;
        delayed = false;
        showLate = () => browser.send(data);
        payload.done = false;
        payload.suggestions = payload.suggestions.slice(0, 3);
        browser.send(JSON.stringify(frame));
        return;
      }
      browser.send(data);
    });
    browser.onMessage((data) => {
      if (typeof data === "string" && data.includes("project.add.request")) {
        requests.push(JSON.parse(data).message.cwd);
        if (requests.length === 1) {
          showLate();
          resumeAdd = () => server.send(data);
          return;
        }
      }
      server.send(data);
    });
  });
  await gotoAppShell(page);
  const checkbox = (name: string) => page.getByRole("checkbox", { name: new RegExp(name) });
  await expect(checkbox("first-recent")).toBeChecked();
  await expect(checkbox("missing-recent")).toBeChecked();
  await expect(page.getByText("Some recent folders could not be loaded.")).toBeVisible();
  await checkbox("later-recent").click();
  await rm(missing, { recursive: true });
  await page.getByRole("button", { name: "Add selected (2)" }).press("Enter");
  await expect(checkbox("slow-recent")).toBeDisabled();
  await expect(checkbox("slow-recent")).not.toBeChecked();
  await expect(checkbox("later-recent")).not.toBeChecked();
  resumeAdd();
  const retry = page.getByRole("button", { name: "Retry missing-recent" });
  await expect(retry).toBeVisible();
  const client = e2eWorkerConnection.workspaceGit;
  expect((await client.listProjects()).projects).toHaveLength(1);
  await page.getByRole("button", { name: "Refresh folders" }).click();
  await expect(page.getByRole("button", { name: "Refresh folders" })).toBeVisible();
  await expect(retry).toBeVisible();
  await mkdir(missing);
  await retry.click();
  await expect(retry).toBeHidden();
  expect(requests).toEqual([first, missing, missing]);
  const projects = (await client.listProjects()).projects;
  expect(projects).toHaveLength(2);
  expect((await client.fetchWorkspaces()).entries).toHaveLength(0);
  await page.getByTestId("open-project-submit").click();
  await expectAddProjectTab(page, "existing");
  const input = addProjectFlowInput(page);
  await input.fill(path.join(later, "absent"));
  await input.press("Enter");
  await expect(input).toHaveValue(path.join(later, "absent"));
  for (const project of projects) await client.removeProject(project.projectId);
});

test.fixme("switching Hosts while a Project add is pending stops the batch", async ({
  page,
  e2eWorkerConnection,
}) => {
  await rm(history, { recursive: true, force: true });
  await seedFolder("pending-one", 1);
  await seedFolder("pending-two", 6);
  const secondaryHome = path.join(home, "secondary");
  await mkdir(secondaryHome);
  await configureWorkerProviders(secondaryHome);
  const other = await startIsolatedHostDaemon("other-project-host", {
    byspaceHome: secondaryHome,
    environment: { HOME: secondaryHome, USERPROFILE: secondaryHome },
  });
  const observer = await connectSeedConnection({ port: other.port });
  let release: (() => void) | undefined;
  try {
    await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
      const server = browser.connectToServer();
      server.onMessage((data) => {
        if (typeof data === "string" && data.includes("project.add.response") && !release) {
          release = () => browser.send(data);
          return;
        }
        browser.send(data);
      });
    });
    await gotoAppShell(page);
    await addConnectedHostAndReload(page, {
      serverId: other.serverId,
      label: "Other Host",
      port: other.port,
    });
    await waitForConnectedHost(page, {
      serverId: other.serverId,
      endpoint: "localhost:" + other.port,
    });
    await page.getByRole("button", { name: "Add selected (2)" }).click();
    await expect.poll(() => !!release).toBe(true);
    await page.getByRole("button", { name: "Switch host" }).click();
    await page.getByTestId("host-chooser-row-" + other.serverId).click();
    await expect(page.getByRole("heading", { name: "Projects on Other Host" })).toBeVisible();
    release?.();
    await expect(page.getByText("No more recent folders.")).toBeVisible();
    await expect(page.getByText(/pending-one|pending-two/)).toHaveCount(0);
    await page.getByTestId("open-project-submit").click();
    await expect(addProjectFlowHostTrigger(page)).toContainText("Other Host");
    expect((await observer.workspaceGit.listProjects()).projects).toHaveLength(0);
    const primary = e2eWorkerConnection.workspaceGit;
    const projects = (await primary.listProjects()).projects;
    expect(projects).toHaveLength(1);
    for (const project of projects) await primary.removeProject(project.projectId);
  } finally {
    await observer.close();
    await other.close();
  }
});
