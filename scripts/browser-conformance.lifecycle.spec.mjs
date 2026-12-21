// Explicit integration check: build the embedded UI and daemon before running this file.
import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";
import { withIsolatedConformanceHost } from "./browser-conformance-host.mjs";

test("a failed conformance callback closes the real worker and removes its home", async () => {
  let owned;
  await assert.rejects(
    withIsolatedConformanceHost(async (host) => {
      owned = host;
      assert.notEqual(new URL(host.base).port, "6777");
      assert.notEqual(new URL(host.base).port, "6778");
      const config = JSON.parse(await readFile(`${host.home}/config.json`, "utf8"));
      assert.equal(config.daemon.providerUpdateChecks, false);
      assert.deepEqual(config.daemon.update, {
        autoCheck: false,
        autoDownload: false,
        idleAutoRestart: false,
      });
      assert.equal(config.daemon.relay.enabled, false);
      assert.equal(config.daemon.tunnel.enabled, false);
      assert.equal(config.chief.heartbeat.enabled, false);
      assert.equal(config.chief.dream.enabled, false);
      assert.equal(config.chief.telegram.enabled, false);
      assert.equal(config.agents.providers.pi.enabled, undefined);
      assert.equal(config.agents.providers.opencode.enabled, false);
      throw new Error("intentional callback failure");
    }),
    /intentional callback failure/,
  );
  assert.throws(() => process.kill(owned.pid, 0), { code: "ESRCH" });
  await assert.rejects(access(owned.home), { code: "ENOENT" });
  await assert.rejects(fetch(`${owned.base}/health`));
});
