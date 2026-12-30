// Use the existing .electron.* Expo resolution without shipping Electron.
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
const cwd = fileURLToPath(new URL("../../packages/app/", import.meta.url));
execFileSync(
  process.execPath,
  [
    "../../node_modules/expo/bin/cli",
    "export",
    "--platform",
    "web",
    "--output-dir",
    "dist-desktop",
    "--max-workers",
    "2",
  ],
  {
    cwd,
    env: { ...process.env, BYSPACE_WEB_PLATFORM: "electron", EXPO_OFFLINE: "1" },
    stdio: "inherit",
  },
);
execFileSync(process.execPath, ["../web/prepare.mjs", "desktop"], { stdio: "inherit" });
