import { createServer, type Server } from "node:http";
import { execFileSync } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { startIsolatedHostDaemon } from "./isolated-host-daemon";

export interface OutdatedDaemon {
  endpoint: string;
  label: string;
  serverId: string;
  close(): Promise<void>;
}

const REPO_ROOT = path.resolve(import.meta.dirname, "../../../..");
const SERVER_ID = "outdated-host";

// The daemon this fixture starts reports a version the app does not have, so its update card has
// a release to find. Copying `.dev/bin/byspace` cannot do that — it is built at the app's version —
// so the binary is built here with an older one.
const OUTDATED_VERSION = "0.0.1-e2e-outdated";

// The release the feed offers. It only has to be newer than the daemon's own version.
const RELEASE_VERSION = "99.0.0";

// How long the fake release host stalls before refusing a download. The card renders the button's
// phase label only while the request is in flight, so the download has to last long enough to be
// observed; a local answer would come back within a frame and the label would never appear.
const RELEASE_STALL_MS = 750;

// Builds the daemon at OUTDATED_VERSION into the given directory.
function buildOutdatedDaemon(binary: string): void {
  execFileSync(
    "go",
    ["build", "-ldflags", `-X main.version=${OUTDATED_VERSION}`, "-o", binary, "."],
    { cwd: REPO_ROOT, stdio: "pipe" },
  );
}

// The asset the daemon looks for on this platform; the feed has to name it exactly.
function releaseAssetName(): string {
  const goos = process.platform === "win32" ? "windows" : process.platform;
  const goarch = process.arch === "x64" ? "amd64" : process.arch;
  return `byspace-${goos}-${goarch}${goos === "windows" ? ".exe" : ""}`;
}

// A release host that answers the feed and then stalls and refuses the download. Pointing the
// daemon at it with BYSPACE_UPDATE_FEED exercises the real lookup and download path offline: the
// update moves through checking → downloading and then fails with the status the card renders.
async function startFailingReleaseHost(): Promise<{ server: Server; url: string }> {
  const asset = releaseAssetName();
  const server = createServer((request, response) => {
    const address = server.address();
    const port = address !== null && typeof address !== "string" ? address.port : 0;
    if (request.url === "/feed") {
      response.setHeader("Content-Type", "application/json");
      response.end(
        JSON.stringify({
          version: RELEASE_VERSION,
          notes: "",
          url: `http://127.0.0.1:${port}/releases/${RELEASE_VERSION}`,
          assets: {
            [asset]: {
              url: `http://127.0.0.1:${port}/download/${asset}`,
              size: 1024,
              sha256: "0".repeat(64),
            },
          },
        }),
      );
      return;
    }
    setTimeout(() => {
      response.statusCode = 500;
      response.end("release unavailable\n");
    }, RELEASE_STALL_MS);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  if (address === null || typeof address === "string") {
    throw new Error("failing release host did not bind a port");
  }
  return { server, url: `http://127.0.0.1:${address.port}` };
}

// A daemon that offers an update and then fails it, so the settings host page has a real failure to
// render. The failure is a download failure against the local release host above, not a stubbed
// response: the daemon really looks the release up, really gets a 500, and reports it.
export async function startOutdatedDaemon(): Promise<OutdatedDaemon> {
  const binaryDir = await mkdtemp(path.join(tmpdir(), "byspace-e2e-outdated-"));
  const binary = path.join(binaryDir, process.platform === "win32" ? "byspace.exe" : "byspace");
  buildOutdatedDaemon(binary);
  const releaseHost = await startFailingReleaseHost();

  const cleanup = async (): Promise<void> => {
    await new Promise<void>((resolve) => releaseHost.server.close(() => resolve()));
    await rm(binaryDir, { recursive: true, force: true }).catch(() => undefined);
  };

  let daemon: Awaited<ReturnType<typeof startIsolatedHostDaemon>>;
  try {
    daemon = await startIsolatedHostDaemon(SERVER_ID, {
      daemonBinary: binary,
      // Let the card's check_and_install trigger attempt the download against the local feed.
      // Periodic checks and idle restarts stay off, so nothing else reaches a release host.
      allowDaemonUpdateDownload: true,
      environment: {
        NODE_ENV: "development",
        BYSPACE_UPDATE_FEED: `${releaseHost.url}/feed`,
      },
    });
  } catch (error) {
    await cleanup();
    throw error;
  }

  return {
    endpoint: `127.0.0.1:${daemon.port}`,
    label: "outdated host",
    serverId: daemon.serverId,
    async close() {
      await daemon.close();
      await cleanup();
    },
  };
}
