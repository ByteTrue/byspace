import { execFileSync } from "node:child_process";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import { expect, test } from "vitest";

// Ask the runner what the two credential-free projects would actually run.
// --list collects tests without starting the global setup, a browser or a daemon.
test("desktop and compact projects collect their own flows and no live provider specs", () => {
  const cli = createRequire(import.meta.url).resolve("@playwright/test/cli");
  const output = execFileSync(
    process.execPath,
    [
      cli,
      "test",
      "--list",
      "--reporter=list",
      "--project=browser",
      "--project=compact",
      "sidebar-workspace\\.spec|core-flows\\.spec|\\.real\\.spec",
    ],
    {
      cwd: fileURLToPath(new URL("../..", import.meta.url)),
      encoding: "utf8",
      env: { ...process.env, FORCE_COLOR: "0" },
    },
  );
  const projectsFor = (file: string) =>
    new Set(
      output
        .split(/\r?\n/)
        .filter((line) => line.includes(file))
        .map((line) => line.match(/\[(browser|compact)\]/)?.[1]),
    );
  expect(projectsFor("sidebar-workspace.spec.ts")).toEqual(new Set(["browser"]));
  expect(projectsFor("core-flows.spec.ts")).toEqual(new Set(["compact"]));
  expect(output).not.toContain(".real.spec.ts");
});
