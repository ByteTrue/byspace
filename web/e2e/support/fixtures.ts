import { test as base, expect, type Page } from "@playwright/test";
import { startOutdatedDaemon, type OutdatedDaemon } from "./helpers/daemon-update";
import { startE2EWorker } from "./helpers/e2e-worker";
import { getE2EDaemonPort } from "./helpers/daemon-port";
import { buildCreateAgentPreferences, buildSeededHost } from "./helpers/daemon-registry";
import {
  createProjectPickerFixture,
  removeProjectPickerFixture,
  type ProjectPickerFixture,
} from "./helpers/project-picker-fixture";
import { connectSeedConnection, type SeedDaemonConnection } from "./helpers/seed-connection";
import { createWithWorkspace, type WithWorkspace } from "./helpers/with-workspace";

const EXTRA_HOSTS_KEY = "@byspace:e2e-extra-hosts";

interface TrackedProjectPickerFixture extends ProjectPickerFixture {
  rememberProjectId: (projectId: string) => void;
}

// Test setup is wired through an `auto: true` fixture rather than `test.beforeEach`.
// `test.beforeEach` declared at the top level of a non-test fixture file is unreliable
// across spec-file boundaries — Playwright sometimes skips it for the first test of a
// subsequent spec when multiple specs run in the same worker. Auto fixtures run
// reliably for every test that uses this `test` object.
const browserTest = base.extend({
  baseURL: async ({}, provide) => {
    const webPort = process.env.E2E_WEB_PORT;
    if (!webPort) {
      throw new Error("E2E_WEB_PORT not set - globalSetup must run first");
    }
    await provide(`http://localhost:${webPort}`);
  },
});

const daemonTest = browserTest.extend<
  { projectOwnership: void },
  {
    e2eDaemonConfig: Record<string, unknown> | undefined;
    e2eDaemonEnvironment: Record<string, string>;
    e2eForkProviders: string[];
    e2eInjectBySpaceTools: boolean;
    e2eWorkerIsolation: string;
    e2eIsolateProviders: boolean;
    e2eWorker: void;
    e2eWorkerConnection: SeedDaemonConnection;
  }
>({
  e2eForkProviders: [[], { scope: "worker", option: true }],
  e2eInjectBySpaceTools: [false, { scope: "worker", option: true }],
  e2eDaemonConfig: [undefined, { scope: "worker", option: true }],
  e2eDaemonEnvironment: [{}, { scope: "worker", option: true }],
  e2eWorkerIsolation: ["", { scope: "worker", option: true }],
  e2eIsolateProviders: [true, { scope: "worker", option: true }],
  e2eWorker: [
    async (
      {
        e2eDaemonConfig,
        e2eDaemonEnvironment,
        e2eForkProviders,
        e2eInjectBySpaceTools,
        e2eWorkerIsolation,
        e2eIsolateProviders,
      },
      provide,
      workerInfo,
    ) => {
      // The key forces a fresh Playwright worker for daemon-global catalog workflows.
      void e2eWorkerIsolation;
      const worker = await startE2EWorker(workerInfo.workerIndex, {
        daemonConfig: e2eDaemonConfig,
        environment: e2eDaemonEnvironment,
        forkProviders: e2eForkProviders,
        injectBySpaceTools: e2eInjectBySpaceTools,
        isolateProviders: e2eIsolateProviders && workerInfo.project.name !== "real-provider",
      });
      try {
        await provide();
      } finally {
        await worker.close();
      }
    },
    { scope: "worker", auto: true },
  ],
  e2eWorkerConnection: [
    async ({ e2eWorker }, provide) => {
      void e2eWorker;
      const connection = await connectSeedConnection();
      try {
        await provide(connection);
      } finally {
        await connection.close().catch(() => undefined);
      }
    },
    { scope: "worker" },
  ],
  projectOwnership: [
    async ({ e2eWorkerConnection }, provide, testInfo) => {
      // Diff project records, not workspaces. A project whose last workspace was archived still
      // exists on the daemon and still shows a sidebar row, but it has no entry in
      // `fetchWorkspaces` — diffing those entries reported those projects as clean and left them
      // behind for every spec that ran later on the same worker.
      const projectIds = async (): Promise<Set<string>> =>
        new Set(
          (await e2eWorkerConnection.workspaceGit.listProjects()).projects.map(
            (project) => project.projectId,
          ),
        );

      const before = await projectIds();

      await provide();

      const leaked = [...(await projectIds())].filter((projectId) => !before.has(projectId));
      for (const projectId of leaked) {
        await e2eWorkerConnection.workspaceGit.removeProject(projectId).catch(() => undefined);
      }
      if (leaked.length > 0) {
        const message = `Test leaked daemon project records: ${leaked.join(", ")}`;
        if (testInfo.status === testInfo.expectedStatus) throw new Error(message);
        await testInfo.attach("project-leaks", { body: message, contentType: "text/plain" });
      }
    },
    { auto: true },
  ],
});

const test = daemonTest.extend<{
  e2eOnboardingCompleted: boolean;
  byspaceE2ESetup: void;
  outdatedDaemon: OutdatedDaemon;
  projectPickerFixture: TrackedProjectPickerFixture;
  withWorkspace: WithWorkspace;
}>({
  e2eOnboardingCompleted: [true, { option: true }],
  byspaceE2ESetup: [
    async ({ page, e2eOnboardingCompleted }, provide, testInfo) => {
      const daemonPort = getE2EDaemonPort();
      const webPort = process.env.E2E_WEB_PORT;
      if (!webPort) {
        throw new Error(
          "E2E_WEB_PORT is not set. Ensure Playwright `globalSetup` serves web/dist and exports E2E_WEB_PORT.",
        );
      }

      // Hard guardrail: never allow tests to hit the developer's default daemon.
      // This blocks both HTTP and WS attempts to :6767 (before any navigation).
      await page.route(/:(6767)\b/, (route) => route.abort());
      await page.routeWebSocket(/:(6767)\b/, async (ws) => {
        await ws.close({ code: 1008, reason: "Blocked connection to localhost:6767 during e2e." });
      });

      const entries: string[] = [];

      page.on("console", (message) => {
        entries.push(`[console:${message.type()}] ${message.text()}`);
      });

      page.on("pageerror", (error) => {
        entries.push(`[pageerror] ${error.message}`);
      });

      const nowIso = new Date().toISOString();
      const seedNonce = Math.random().toString(36).slice(2);
      const serverId = process.env.E2E_SERVER_ID;
      if (!serverId) {
        throw new Error("E2E_SERVER_ID is not set - expected from the Playwright worker fixture.");
      }
      const relayPort = process.env.E2E_RELAY_PORT;
      const relayDaemonPublicKeyB64 = process.env.E2E_RELAY_DAEMON_PUBLIC_KEY;
      const testDaemon = buildSeededHost({
        serverId,
        endpoint: `127.0.0.1:${daemonPort}`,
        ...(relayPort && relayDaemonPublicKeyB64
          ? {
              relayEndpoint: `127.0.0.1:${relayPort}`,
              relayDaemonPublicKeyB64,
            }
          : {}),
        nowIso,
      });
      const createAgentPreferences = buildCreateAgentPreferences();

      await page.addInitScript(
        ({ daemon, preferences, seedNonce: nonce, extraHostsKey, onboardingCompleted }) => {
          // `addInitScript` runs on every navigation (including reloads). Some tests intentionally
          // override storage and reload; they can opt out of seeding for the *next* navigation by
          // setting this flag before the reload.
          const disableOnceKey = "@byspace:e2e-disable-default-seed-once";
          const disableValue = localStorage.getItem(disableOnceKey);
          if (disableValue) {
            localStorage.removeItem(disableOnceKey);
            if (disableValue === nonce) {
              return;
            }
          }

          localStorage.setItem("@byspace:e2e", "1");
          if (onboardingCompleted && !localStorage.getItem("@byspace:setup-completed")) {
            localStorage.setItem("@byspace:setup-completed", new Date().toISOString());
          }
          // Existing timeline specs inspect individual rows. Keep their Full fixture unless a spec selects its own display.
          if (!localStorage.getItem("@byspace:app-settings")) {
            localStorage.setItem(
              "@byspace:app-settings",
              JSON.stringify({ timelineDetailLevel: "detailed" }),
            );
          }
          localStorage.setItem("@byspace:e2e-seed-nonce", nonce);

          const rawExtraHosts = localStorage.getItem(extraHostsKey);
          const extraHosts = rawExtraHosts ? JSON.parse(rawExtraHosts) : [];

          // Hard-reset anything that could point to a developer's real daemon.
          localStorage.setItem("@byspace:daemon-registry", JSON.stringify([daemon, ...extraHosts]));
          localStorage.removeItem("@byspace:settings");
          localStorage.setItem("@byspace:create-agent-preferences", JSON.stringify(preferences));
        },
        {
          daemon: testDaemon,
          preferences: createAgentPreferences,
          seedNonce,
          extraHostsKey: EXTRA_HOSTS_KEY,
          onboardingCompleted: e2eOnboardingCompleted,
        },
      );

      await provide();

      if (entries.length > 0 && testInfo.status !== testInfo.expectedStatus) {
        await testInfo.attach("browser-console", {
          body: entries.join("\n"),
          contentType: "text/plain",
        });
        // An attachment only lands in an HTML report. Printing on request is what makes a failing
        // spec debuggable with --reporter=line.
        if (process.env.E2E_PRINT_CONSOLE === "1") console.log(entries.join("\n"));
      }
    },
    { auto: true },
  ],
  outdatedDaemon: async ({}, provide) => {
    const daemon = await startOutdatedDaemon();
    await provide(daemon);
    await daemon.close();
  },
  projectPickerFixture: async ({}, provide) => {
    const resource = await createProjectPickerFixture();
    const { fixture } = resource;
    let projectId: string | null = null;
    try {
      await provide({
        ...fixture,
        rememberProjectId: (openedProjectId) => {
          projectId = openedProjectId;
        },
      });
    } finally {
      try {
        const connection = await connectSeedConnection();
        try {
          await removeProjectPickerFixture(connection, fixture, projectId);
        } finally {
          await connection.close();
        }
      } finally {
        await resource.removeDirectory();
      }
    }
  },
  withWorkspace: async ({ page }, provide) => {
    const handle = createWithWorkspace(page);
    await provide(handle.withWorkspace);
    await handle.cleanup();
  },
});

export { daemonTest, test, browserTest, expect, type Page };
