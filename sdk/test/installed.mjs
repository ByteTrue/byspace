import { execFileSync } from "node:child_process";
import { copyFileSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const sdk = fileURLToPath(new URL("../", import.meta.url));
const tsc = fileURLToPath(new URL("../../node_modules/typescript/bin/tsc", import.meta.url));
const consumer = mkdtempSync(join(tmpdir(), "byspace-sdk-consumer-"));
const env = { ...process.env };
delete env.NODE_PATH;
delete env.NODE_OPTIONS;

function npm(args) {
  return execFileSync(process.execPath, [process.env.npm_execpath, ...args, "--offline"], {
    cwd: consumer,
    env,
    encoding: "utf8",
    timeout: 120_000,
  });
}

try {
  writeFileSync(join(consumer, "package.json"), '{"private":true,"type":"module"}');
  const [pack] = JSON.parse(npm(["pack", sdk, "--json"]));
  npm(["install", "--ignore-scripts", "--no-audit", "--no-fund", join(consumer, pack.filename)]);
  for (const fixture of ["consumer.mjs", "types.mts", "agent.mjs"]) {
    copyFileSync(new URL(fixture, import.meta.url), join(consumer, fixture));
  }
  execFileSync(
    process.execPath,
    [tsc, "--module", "nodenext", "--target", "es2022", "--strict", "--noEmit", "types.mts"],
    { cwd: consumer, env, stdio: "inherit", timeout: 30_000 },
  );
  execFileSync(process.execPath, ["consumer.mjs"], {
    cwd: consumer,
    env,
    stdio: "inherit",
    timeout: 8_000,
  });
  if (process.argv.includes("--agent")) {
    execFileSync(
      "go",
      ["test", "-count=1", "-v", "./internal/server", "-run", "^TestInstalledAgentConsumer$"],
      {
        cwd: join(sdk, ".."),
        env: { ...env, BYSPACE_SDK_CONSUMER: join(consumer, "agent.mjs") },
        stdio: "inherit",
      },
    );
  }
  console.log(
    `Packed ${pack.filename} (${pack.size} bytes compressed, ${pack.unpackedSize} bytes unpacked)`,
  );
} finally {
  rmSync(consumer, { recursive: true, force: true });
}
