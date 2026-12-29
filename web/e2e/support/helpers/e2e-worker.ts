import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { chmod, mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { forkBySpaceHomeMetadata, resolveBySpaceHomePath } from "./byspace-home-fork";
import { startIsolatedHostDaemon } from "./isolated-host-daemon";
import { startLocalGoRelay, type LocalGoRelay } from "./local-go-relay";
import { configureWorkerProviders, writeWorkerDaemonConfig } from "./worker-provider-config";

export interface E2EWorker {
  close(): Promise<void>;
}

export interface E2EWorkerOptions {
  forkProviders?: string[];
  injectBySpaceTools?: boolean;
  daemonConfig?: Record<string, unknown>;
  environment?: Record<string, string>;
  /** Real-provider suites opt out; ordinary workers use only explicit provider fixtures. */
  isolateProviders?: boolean;
}

function resolveOptionalHome(value: string | undefined): string | null {
  const trimmed = value?.trim();
  if (!trimmed) return null;
  return resolveBySpaceHomePath(trimmed === "current" ? "~/.byspace" : trimmed);
}

async function createFakeEditorBin(): Promise<string> {
  const binDir = await mkdtemp(path.join(tmpdir(), "byspace-e2e-editor-bin-"));
  let realGhPath = "";
  try {
    const locator = process.platform === "win32" ? "where.exe" : "which";
    const candidates = execFileSync(locator, ["gh"], { encoding: "utf8" })
      .split(/\r?\n/u)
      .map((candidate) => candidate.trim())
      .filter(Boolean);
    realGhPath =
      candidates.find(
        (candidate) =>
          process.platform !== "win32" || !/\.(?:cmd|bat)$/iu.test(path.extname(candidate)),
      ) ?? "";
  } catch {
    // The local GitHub fixture remains usable without a system gh binary.
  }
  const fakeEditorSource = `#!/usr/bin/env node
const fs = require("fs");
const path = require("path");
const recordPath = process.env.BYSPACE_E2E_EDITOR_RECORD_PATH;
if (recordPath) {
  fs.appendFileSync(recordPath, JSON.stringify({
    command: path.basename(process.argv[1]),
    args: process.argv.slice(2),
    cwd: process.cwd(),
    at: Date.now()
  }) + "\\n");
}
`;
  for (const editorCommand of ["cursor", "code"]) {
    const editorPath = path.join(binDir, editorCommand);
    await writeFile(editorPath, fakeEditorSource);
    await chmod(editorPath, 0o755);
    if (process.platform === "win32") {
      await writeFile(`${editorPath}.cmd`, `@node "%~dp0${editorCommand}" %*\r\n`);
    }
  }

  const fakeGhPath = path.join(binDir, "gh");
  const fakeGhSource = `#!/usr/bin/env node
const { spawnSync } = require("child_process");
const args = process.argv.slice(2);
const fixtureRemote = "https://github.com/byspace-e2e/local-fixture.git";
const origin = spawnSync("git", ["config", "--get", "remote.origin.url"], {
  encoding: "utf8",
  stdio: ["ignore", "pipe", "ignore"]
}).stdout?.trim();

const composerSearchRemote = "https://github.com/byspace-e2e/composer-search-fixture.git";
if (origin === composerSearchRemote) {
  const command = args.slice(0, 2).join(" ");
  if (command === "auth status") process.exit(0);
  if (command === "issue list" || command === "pr list") {
    const query = args.includes("--search") ? args[args.indexOf("--search") + 1] : "";
    const matchingCommand = query === "latest" ? "pr list" : "issue list";
    if (!["", "previous", "latest"].includes(query) || command !== matchingCommand) {
      process.stdout.write("[]");
      process.exit(0);
    }
    const issue = command === "issue list";
    const itemPath = issue ? "/issues/7" : "/pull/7";
    const item = {
      number: 7,
      title: issue ? "Previous issue" : "Latest change request",
      url: composerSearchRemote.slice(0, -4) + itemPath,
      state: "OPEN",
      body: null,
      labels: [],
    };
    process.stdout.write(JSON.stringify([item]));
    process.exit(0);
  }
  process.stderr.write("Unsupported composer search fixture command: " + args.join(" ") + "\\n");
  process.exit(1);
}

if (origin === fixtureRemote) {
  const command = args.slice(0, 2).join(" ");
  if (command === "auth status") process.exit(0);
  if (command === "repo view") {
    process.stdout.write(JSON.stringify({ owner: { login: "byspace-e2e" }, name: "local-fixture", parent: null }));
    process.exit(0);
  }
  if (command === "issue list") {
    process.stdout.write("[]");
    process.exit(0);
  }
  if (command === "pr list" || command === "pr view") {
    const isFork = args.includes("2");
    const pr = {
      number: isFork ? 2 : 1,
      title: "Use pasted PR as start ref",
      url: "https://github.com/byspace-e2e/local-fixture/pull/" + (isFork ? 2 : 1),
      state: "OPEN",
      body: null,
      labels: [],
      baseRefName: "main",
      headRefName: isFork ? "pr-branch-2" : "pr-branch-1",
      updatedAt: "2026-01-01T00:00:00Z"
    };
    process.stdout.write(JSON.stringify(command === "pr list" ? [pr] : pr));
    process.exit(0);
  }
  if (command === "api graphql" && args.some((arg) => arg.includes("PullRequestCheckoutTarget"))) {
    const isFork = args.some((arg) => arg === "number=2");
    process.stdout.write(JSON.stringify({
      data: { repository: { pullRequest: {
        number: isFork ? 2 : 1,
        baseRefName: "main",
        headRefName: isFork ? "pr-branch-2" : "pr-branch-1",
        isCrossRepository: isFork,
        headRepositoryOwner: { login: isFork ? "fork-owner" : "byspace-e2e" },
        headRepository: {
          sshUrl: isFork ? "git@github.com:fork-owner/local-fixture.git" : "git@github.com:byspace-e2e/local-fixture.git",
          url: isFork ? "https://github.com/fork-owner/local-fixture" : fixtureRemote
        }
      } } }
    }));
    process.exit(0);
  }
  process.stderr.write("Unsupported local GitHub fixture command: " + args.join(" ") + "\\n");
  process.exit(1);
}

const realGhPath = ${JSON.stringify(realGhPath)};
if (!realGhPath) process.exit(127);
const result = spawnSync(realGhPath, args, { stdio: "inherit" });
process.exit(result.status ?? 1);
`;
  await writeFile(fakeGhPath, fakeGhSource);
  await chmod(fakeGhPath, 0o755);
  if (process.platform === "win32") {
    await writeFile(`${fakeGhPath}.cmd`, '@node "%~dp0gh" %*\r\n');
  }
  return binDir;
}

async function applyMetadataFork(targetHome: string, providerIds: string[]): Promise<void> {
  const sourceHome = resolveOptionalHome(process.env.E2E_FORK_BYSPACE_HOME_FROM);
  if (!sourceHome) return;
  const result = await forkBySpaceHomeMetadata({ sourceHome, targetHome });
  process.env.E2E_FORK_SOURCE_BYSPACE_HOME = result.sourceHome;
  process.env.E2E_FORK_TARGET_BYSPACE_HOME = result.targetHome;
  process.env.E2E_FORK_COPIED_FILES = String(result.copiedFiles);
  process.env.E2E_FORK_COPIED_BYTES = String(result.copiedBytes);

  if (providerIds.length === 0) return;

  const sourceConfig = JSON.parse(
    await readFile(path.join(result.sourceHome, "config.json"), "utf8"),
  );
  const sourceProviders = sourceConfig.agents?.providers ?? {};
  const providers = Object.fromEntries(
    providerIds.map((providerId: string) => {
      const provider = sourceProviders[providerId];
      if (!provider) {
        throw new Error(`E2E provider '${providerId}' is not configured in ${result.sourceHome}`);
      }
      return [providerId, provider];
    }),
  );
  await writeWorkerDaemonConfig(targetHome, { version: 1, agents: { providers } });
}

export async function startE2EWorker(
  workerIndex: number,
  options: E2EWorkerOptions = {},
): Promise<E2EWorker> {
  const requestedRoot = resolveOptionalHome(process.env.E2E_BYSPACE_HOME);
  const byspaceHome = requestedRoot
    ? path.join(requestedRoot, `worker-${workerIndex}`)
    : await mkdtemp(path.join(tmpdir(), `byspace-e2e-worker-${workerIndex}-`));
  const preserveHome = Boolean(requestedRoot) || process.env.E2E_KEEP_BYSPACE_HOME === "1";
  const fakeEditorBin = await createFakeEditorBin();
  const editorRecordPath = path.join(byspaceHome, "editor-open-records.jsonl");
  const serverId = `srv_e2e_worker_${workerIndex}`;

  let relay: LocalGoRelay | null = null;
  let daemon: Awaited<ReturnType<typeof startIsolatedHostDaemon>> | null = null;
  try {
    await mkdir(byspaceHome, { recursive: true });
    await applyMetadataFork(byspaceHome, options.forkProviders ?? []);
    // Worker-scoped fixture config lets a spec exercise provider discovery without
    // reading the developer's provider state or sharing configuration with other specs.
    if (options.daemonConfig) {
      await writeWorkerDaemonConfig(byspaceHome, options.daemonConfig);
    }
    await configureWorkerProviders(byspaceHome, options.isolateProviders !== false);
    if (options.injectBySpaceTools) {
      await enableBySpaceTools(byspaceHome);
    }
    if (process.env.BYSPACE_TERMINAL_TRANSPORT === "relay") {
      relay = await startLocalGoRelay();
    }
    daemon = await startIsolatedHostDaemon(serverId, {
      byspaceHome,
      preserveHome,
      ...(relay ? { mutableRelay: { enabled: true, endpoint: relay.endpoint } } : {}),
      environment: {
        NODE_ENV: "development",
        PATH: `${fakeEditorBin}${path.delimiter}${process.env.PATH ?? ""}`,
        BYSPACE_E2E_EDITOR_RECORD_PATH: editorRecordPath,
        // Specs assume exact workspace counts; the daemon-owned Home
        // workspace would shift them by one.
        BYSPACE_DISABLE_HOME_WORKSPACE: "1",
        // Set by a spec run that wants to prove the checkout-observation path is what refreshed
        // the UI; the daemon then keeps no watcher and only the old pollers remain.
        BYSPACE_DISABLE_FILE_OBSERVATION: process.env.BYSPACE_DISABLE_FILE_OBSERVATION ?? "",
        ...options.environment,
      },
    });

    process.env.E2E_DAEMON_PORT = String(daemon.port);
    process.env.E2E_SERVER_ID = daemon.serverId;
    process.env.E2E_BYSPACE_HOME = daemon.byspaceHome;
    process.env.E2E_EDITOR_RECORD_PATH = editorRecordPath;
    if (relay) {
      const keypair = JSON.parse(
        await readFile(path.join(daemon.byspaceHome, "daemon-keypair.json"), "utf8"),
      ) as { publicKeyB64?: unknown };
      if (typeof keypair.publicKeyB64 !== "string" || keypair.publicKeyB64.length === 0) {
        throw new Error("Isolated daemon keypair did not contain a public key");
      }
      process.env.E2E_RELAY_PORT = String(relay.port);
      process.env.E2E_RELAY_DAEMON_PUBLIC_KEY = keypair.publicKeyB64;
    } else {
      delete process.env.E2E_RELAY_PORT;
      delete process.env.E2E_RELAY_DAEMON_PUBLIC_KEY;
    }

    const runningDaemon = daemon;
    console.log(
      `[e2e] Worker ${workerIndex} daemon started on port ${runningDaemon.port}, home: ${runningDaemon.byspaceHome}`,
    );
    return {
      close: async () => {
        try {
          await runningDaemon.close();
        } finally {
          try {
            await relay?.close();
          } finally {
            await rm(fakeEditorBin, { recursive: true, force: true });
            console.log(`[e2e] Worker ${workerIndex} daemon stopped`);
          }
        }
      },
    };
  } catch (error) {
    await daemon?.close().catch(() => undefined);
    await relay?.close().catch(() => undefined);
    await rm(fakeEditorBin, { recursive: true, force: true });
    if (!preserveHome) await rm(byspaceHome, { recursive: true, force: true });
    throw error;
  }
}

async function enableBySpaceTools(byspaceHome: string): Promise<void> {
  const configPath = path.join(byspaceHome, "config.json");
  const existing = existsSync(configPath)
    ? JSON.parse(await readFile(configPath, "utf8"))
    : { version: 1 };
  await writeWorkerDaemonConfig(byspaceHome, {
    ...existing,
    daemon: {
      ...existing.daemon,
      mcp: {
        ...existing.daemon?.mcp,
        enabled: true,
        injectIntoAgents: true,
      },
    },
  });
}
