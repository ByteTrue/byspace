import { execFile, execFileSync, spawn } from "node:child_process";
import { copyFileSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const sdk = fileURLToPath(new URL("../", import.meta.url));
const tsc = fileURLToPath(new URL("../../node_modules/typescript/bin/tsc", import.meta.url));
const env = { ...process.env };
delete env.NODE_PATH;
delete env.NODE_OPTIONS;

function npm(consumer, args) {
  return execFileSync(process.execPath, [process.env.npm_execpath, ...args, "--offline"], {
    cwd: consumer,
    env,
    encoding: "utf8",
    timeout: 120_000,
  });
}

function install(consumer) {
  writeFileSync(join(consumer, "package.json"), '{"private":true,"type":"module"}');
  const [pack] = JSON.parse(npm(consumer, ["pack", sdk, "--json"]));
  npm(consumer, [
    "install",
    "--ignore-scripts",
    "--no-audit",
    "--no-fund",
    join(consumer, pack.filename),
  ]);
  console.log(
    `Packed ${pack.filename} (${pack.size} bytes compressed, ${pack.unpackedSize} bytes unpacked)`,
  );
}

function checkTypes(consumer, fixture, options = []) {
  execFileSync(
    process.execPath,
    [
      tsc,
      "--module",
      "nodenext",
      "--target",
      "es2022",
      "--strict",
      "--noEmit",
      ...options,
      fixture,
    ],
    { cwd: consumer, env, stdio: "inherit", timeout: 30_000 },
  );
}

const consumer = mkdtempSync(join(tmpdir(), "byspace-sdk-consumer-"));
try {
  install(consumer);
  for (const fixture of ["consumer.mjs", "types.mts"]) {
    copyFileSync(new URL(fixture, import.meta.url), join(consumer, fixture));
  }
  checkTypes(consumer, "types.mts");
  execFileSync(process.execPath, ["consumer.mjs"], {
    cwd: consumer,
    env,
    stdio: "inherit",
    timeout: 8_000,
  });
  if (process.argv.includes("--agent")) {
    copyFileSync(new URL("agent.mjs", import.meta.url), join(consumer, "agent.mjs"));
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
  if (process.argv.includes("--workspace")) {
    const { withIsolatedConformanceHost } =
      await import("../../scripts/browser-conformance-host.mjs");
    await withIsolatedConformanceHost(async ({ base, serverId }) => {
      for (const fixture of ["workspace.mts", "scope.mjs"]) {
        copyFileSync(new URL(fixture, import.meta.url), join(consumer, fixture));
      }
      const url = new URL("/ws", base);
      url.protocol = "ws:";
      const abort = new AbortController();
      const interrupt = () => abort.abort();
      process.once("SIGINT", interrupt);
      process.once("SIGTERM", interrupt);
      try {
        const { stdout, stderr } = await promisify(execFile)(
          process.execPath,
          ["workspace.mts", url.href, serverId],
          { cwd: consumer, env, timeout: 60_000, signal: abort.signal },
        );
        process.stdout.write(stdout);
        process.stderr.write(stderr);
      } finally {
        process.removeListener("SIGINT", interrupt);
        process.removeListener("SIGTERM", interrupt);
      }
      checkTypes(consumer, "workspace.mts", [
        "--allowJs",
        "--typeRoots",
        fileURLToPath(new URL("../../node_modules/@types", import.meta.url)),
        "--types",
        "node",
      ]);
    });
  }
  if (process.argv.includes("--host") || process.env.BYSPACE_SDK_HOST_TEST === "1") {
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
} finally {
  rmSync(consumer, { recursive: true, force: true });
}
