#!/usr/bin/env node
// Runs the tray-hosted executable in dev mode against this checkout's .dev/byspace-home on
// 127.0.0.1:6778. Running the executable is the daemon, so a dev daemon that already owns this
// home makes this process report it and exit.
import { execFileSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { configureDevBySpaceHome, runDevChild } from "./dev-home.mjs";

const rootDir = resolve(fileURLToPath(import.meta.url), "../..");
const binary = resolve(
  rootDir,
  ".dev",
  "bin",
  process.platform === "win32" ? "byspace-app.exe" : "byspace-app",
);

// Node refuses to spawn .cmd/.bat without a shell (EINVAL), so npm needs shell:true on Windows.
const npmOpts = { cwd: rootDir, stdio: "inherit", shell: process.platform === "win32" };

if (process.env.BYSPACE_SERVICE_DAEMON_PORT && !process.env.BYSPACE_LISTEN) {
  process.env.BYSPACE_LISTEN = `127.0.0.1:${process.env.BYSPACE_SERVICE_DAEMON_PORT}`;
} else {
  process.env.BYSPACE_LISTEN = process.env.BYSPACE_LISTEN || "127.0.0.1:6778";
}

if (process.env.BYSPACE_WORKTREE_PATH && !process.env.BYSPACE_DEV_ROOT) {
  process.env.BYSPACE_DEV_ROOT = process.env.BYSPACE_WORKTREE_PATH;
}

configureDevBySpaceHome();
process.env.BYSPACE_CORS_ORIGINS = process.env.BYSPACE_CORS_ORIGINS || "*";
process.env.BYSPACE_NODE_ENV = process.env.BYSPACE_NODE_ENV || "development";

// The daemon always serves the interface embedded in the binary, so a web/ change needs the
// bundle re-exported (npm run build:daemon-web-ui) and a Go rebuild. There is no static-directory
// override for the daemon to take.

const skipBuild = process.env.BYSPACE_SKIP_DEV_DESKTOP_BUILD === "1";
if (!skipBuild) {
  if (process.env.BYSPACE_SKIP_DEV_WEB_BUILD !== "1") {
    execFileSync("npm", ["run", "build", "--workspace=@bytetrue/web"], npmOpts);
  }
  execFileSync("make", ["build-app"], { cwd: rootDir, stdio: "inherit" });
}

if (!existsSync(binary)) {
  process.stderr.write(`${binary} is missing. Run \`make build-app\` in ${rootDir}.\n`);
  process.exit(1);
}

// macOS: run the binary from inside an app bundle, as the packaged app does.
function devMacBundle() {
  const bundle = resolve(rootDir, ".dev", "build", "BySpace Dev.app");
  const executable = resolve(bundle, "Contents", "MacOS", "byspace-app");
  mkdirSync(resolve(bundle, "Contents", "MacOS"), { recursive: true });
  copyFileSync(binary, executable);
  const plist = readFileSync(resolve(rootDir, "build", "darwin", "Info.plist"), "utf8")
    .replaceAll("@VERSION@", "0.0.0-dev")
    .replace("<string>com.bytetrue.byspace</string>", "<string>com.bytetrue.byspace.dev</string>")
    .replace(
      "<key>CFBundleExecutable</key><string>byspace</string>",
      "<key>CFBundleExecutable</key><string>byspace-app</string>",
    )
    .replace(
      "<key>CFBundleName</key><string>BySpace</string>",
      "<key>CFBundleName</key><string>BySpace Dev</string>",
    )
    .replace(
      "<key>CFBundleDisplayName</key><string>BySpace</string>",
      "<key>CFBundleDisplayName</key><string>BySpace Dev</string>",
    )
    // The dev app must not claim byspace:// links from the installed one.
    .replace(/\t<key>CFBundleURLTypes<\/key>[\s\S]*?\n\t<\/array>\n/, "");
  writeFileSync(resolve(bundle, "Contents", "Info.plist"), plist);
  execFileSync("codesign", ["--force", "--sign", "-", bundle], { stdio: "inherit" });
  return executable;
}
const launchBinary = process.platform === "darwin" ? devMacBundle() : binary;

console.log("══════════════════════════════════════════════════════");
console.log("  BySpace Desktop Tray Host Dev");
console.log("══════════════════════════════════════════════════════");
console.log(`  Home:    ${process.env.BYSPACE_HOME}`);
console.log(`  Daemon:  ${process.env.BYSPACE_LISTEN}`);
console.log(`  Binary:  ${launchBinary}`);
console.log(`  Web UI:  http://${process.env.BYSPACE_LISTEN}/`);
console.log("══════════════════════════════════════════════════════");

// Running the executable is the daemon, so the desktop dev host starts it with no subcommand.
await runDevChild(launchBinary, [], { cwd: rootDir, env: process.env });
