// npm is only a development launcher. Keep the actual executable on disk so a
// managed daemon can start and restart workers after the CLI exits.
import { spawnSync } from "node:child_process";
import { existsSync, lstatSync, mkdirSync } from "node:fs";
import { resolve } from "node:path";

const [mode, ...args] = process.argv.slice(2);
const exe = resolve("build", process.platform === "win32" ? "byspace.exe" : "byspace");
if (!existsSync(exe)) {
  console.error("Build BySpace first with npm run build:desktop or npm run build:headless.");
  process.exit(1);
}
if (args.some((arg) => arg === "--home" || arg === "--host")) {
  console.error("Use the built executable directly to select a different installation.");
  process.exit(1);
}

const home = resolve(".dev", "byspace-home");
for (const dir of [resolve(".dev"), home]) {
  // Let the Go entry point create the data directory with its native owner.
  if (dir === home && !existsSync(dir)) continue;
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  if (!lstatSync(dir).isDirectory()) throw new Error("Expected a local directory: " + dir);
}
const env = { ...process.env };
for (const key of Object.keys(env)) {
  if (/^BYSPACE_/i.test(key)) delete env[key];
}
env.BYSPACE_HOME = home;

function run(command, quiet = false) {
  const result = spawnSync(exe, command, {
    env,
    stdio: ["inherit", quiet ? "ignore" : "inherit", "inherit"],
  });
  if (result.error) throw result.error;
  if (result.status !== 0) process.exit(result.status ?? 1);
}

// Managed starts (including Wails) use persisted configuration. Seed it once.
if (!existsSync(resolve(home, "config.json"))) {
  run(["daemon", "config", "set", "daemon.listen", "127.0.0.1:6868"], true);
}
if (mode === "web") {
  env.BYSPACE_WEB_UI_ENABLED = "1";
  env.BYSPACE_LISTEN = "127.0.0.1:6868";
  env.BYSPACE_RELAY_ENABLED = "0";
  run(["daemon", "run", ...args]);
} else if (mode === "desktop") {
  run(["desktop", ...args]);
} else if (mode === "cli") {
  run(args.length ? args : ["--help"]);
} else {
  throw new Error("Unknown BySpace development mode");
}
