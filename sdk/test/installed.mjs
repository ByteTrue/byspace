import { execFileSync, spawn } from "node:child_process";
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
  for (const fixture of ["consumer.mjs", "types.mts"]) {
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
  if (process.env.BYSPACE_SDK_HOST_TEST === "1") {
    process.env.E2E_WEB_PORT = "0";
    const { registerHost, startHostFixture, startReplyDropProxy } =
      await import("./host-fixture.mjs");
    const hosts = [];
    let proxy;
    try {
      hosts.push(await startHostFixture("sdk-north"));
      hosts.push(await startHostFixture("sdk-south"));
      await registerHost(hosts[0], hosts[1]);
      proxy = await startReplyDropProxy(hosts[0]);
      copyFileSync(
        new URL("host-consumer.mjs", import.meta.url),
        join(consumer, "host-consumer.mjs"),
      );
      await new Promise((resolve, reject) => {
        const child = spawn(process.execPath, ["host-consumer.mjs"], {
          cwd: consumer,
          env: { ...env, SDK_NORTH: hosts[0].url, SDK_SOUTH: hosts[1].url, SDK_PROXY: proxy.url },
          stdio: "inherit",
          timeout: 30_000,
        });
        child.once("error", reject);
        child.once("exit", (code, signal) => {
          if (code === 0) resolve();
          else reject(new Error(`Installed Host consumer exited with ${code ?? signal}`));
        });
      });
      if (proxy.writes !== 1) throw new Error("A lost rename acknowledgement must not replay");
    } finally {
      await proxy?.close();
      await Promise.all(hosts.map((host) => host.close()));
    }
  }
  console.log(
    `Packed ${pack.filename} (${pack.size} bytes compressed, ${pack.unpackedSize} bytes unpacked)`,
  );
} finally {
  rmSync(consumer, { recursive: true, force: true });
}
