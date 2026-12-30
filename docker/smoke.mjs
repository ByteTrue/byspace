// Run against a freshly built local image and an isolated Compose project.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";

process.env.BYSPACE_HOST_PORT = "0";
const project = "byspace-" + randomUUID();
const docker = (...args) => execFileSync("docker", args, { encoding: "utf8" }).trim();
const compose = (...args) =>
  docker("compose", "-p", project, "-f", "docker/docker-compose.example.yml", ...args);
const config = JSON.parse(compose("config", "--format", "json"));
const [service] = Object.values(config.services);
assert.deepEqual(service.ports.map((port) => port.host_ip), ["127.0.0.1"]);
const id = () => compose("ps", "-q", "byspace");
const cli = (...args) => JSON.parse(compose("exec", "-T", "byspace", "byspace", "--json", ...args));
const start = () => compose("up", "-d", "--wait", "--wait-timeout", "30");
try {
  start();
  const status = cli("daemon", "status");
  assert.equal(status.localDaemon, "running");
  assert.equal(status.webUiEnabled, true);
  assert.equal(status.relayEnabled, false);
  assert.equal(docker("inspect", "-f", "{{.State.Health.Status}}", id()), "healthy");
  const port = compose("port", "byspace", "6867");
  assert.match(port, /^127\.0\.0\.1:\d+$/);
  const origin = "http://" + port;
  assert.equal((await (await fetch(origin + "/api/health")).json()).status, "ok");
  assert.match(await (await fetch(origin)).text(), /\/_expo\/static\//);
  console.log("healthy, embedded Expo available, Relay off", port);

  cli("daemon", "config", "set", "features.webUi.enabled", "false");
  const previous = id();
  compose("stop", "-t", "10");
  assert.equal(docker("inspect", "-f", "{{.State.ExitCode}}", previous), "0");
  compose("rm", "-f");
  start();
  assert.notEqual(id(), previous);
  const restarted = cli("daemon", "status");
  assert.ok(status.serverId && restarted.serverId === status.serverId);
  assert.equal(restarted.webUiEnabled, false);
  const base = "http://" + compose("port", "byspace", "6867");
  assert.equal((await fetch(base)).status, 404);
  assert.equal((await fetch(base + "/api/health")).status, 200);
  console.log("SIGTERM exit 0, identity restored, Web disabled, management available");
} finally {
  compose("down", "--volumes");
}
