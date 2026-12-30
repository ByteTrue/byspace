import assert from "node:assert/strict";
import { createBySpaceClient } from "@bytetrue/sdk";

const north = createBySpaceClient({ url: process.env.SDK_NORTH, serverId: "sdk-north" });
const routedOrigin = createBySpaceClient({ url: process.env.SDK_PROXY, serverId: "sdk-north" });
const routed = createBySpaceClient({ origin: routedOrigin, serverId: "sdk-south" });
const south = createBySpaceClient({ url: process.env.SDK_SOUTH, serverId: "sdk-south" });
const sharedLabel = (config) => config.providers.find(({ id }) => id === "shared")?.label;
const rename = (config, label) => ({
  serverId: config.serverId,
  provider: "shared",
  revision: config.providerRevision,
  label,
});

function reconnected(client) {
  let disconnected = false;
  return new Promise((resolve) => {
    const stop = client.subscribeConnectionStatus((status) => {
      if (status === "disconnected") disconnected = true;
      if (disconnected && status === "connected") {
        stop();
        resolve();
      }
    });
  });
}

try {
  await Promise.all([north.connect(), south.connect(), routedOrigin.connect()]);
  console.log("Direct Hosts connected");
  await routed.connect();
  console.log("Fixture routed Host connected");
  assert.equal((await north.getDaemonStatus()).serverId, "sdk-north");
  assert.equal((await south.getDaemonStatus()).serverId, "sdk-south");

  const northConfig = await north.config.get();
  const southConfig = await south.config.get();
  const northProvider = northConfig.providers.find(({ id }) => id === "shared");
  const southProvider = southConfig.providers.find(({ id }) => id === "shared");
  assert.equal(northProvider.label, "sdk-north");
  assert.equal(southProvider.label, "sdk-south");
  assert.doesNotMatch(JSON.stringify([northConfig, southConfig]), /synthetic-secret-marker/);
  assert.equal(sharedLabel(await routed.config.get()), "sdk-south");
  console.log("Two real Hosts expose distinct redacted config for provider shared");

  const wrongPin = createBySpaceClient({
    url: process.env.SDK_NORTH,
    serverId: "sdk-south",
    reconnect: false,
  });
  try {
    await assert.rejects(wrongPin.connect(), { code: "HOST_IDENTITY_MISMATCH" });
  } finally {
    await wrongPin.close();
  }
  await assert.rejects(south.config.renameProvider(rename(northConfig, "foreign")), {
    code: "INVALID_INPUT",
  });

  const initial = await north.usage.list({ sourceId: "omp" });
  assert.equal(initial.providers[0].status, "not_fetched");
  assert.deepEqual(initial.providers[0].windows, []);
  const refreshed = await north.usage.refresh("omp");
  assert.equal(refreshed.providers.length, 1);
  assert.equal(refreshed.providers[0].accountLabel, "openai-codex · sdk-north@example.test");
  assert.equal(refreshed.providers[0].windows[0].usedPct, 25);
  const otherSource = await north.usage.list({ sourceId: "omp-alt" });
  assert.equal(otherSource.providers[0].status, "not_fetched");
  const otherHost = await south.usage.list({ sourceId: "omp" });
  assert.equal(otherHost.providers[0].status, "not_fetched");
  const southAccount = (await south.usage.refresh("omp")).providers[0];
  assert.notEqual(southAccount.accountId, refreshed.providers[0].accountId);
  assert.equal(southAccount.accountLabel, "openai-codex · sdk-south@example.test");
  assert.equal((await north.usage.refresh("omp-alt")).providers[0].status, "error");
  assert.equal((await north.usage.list({ sourceId: "omp" })).providers[0].status, "available");
  console.log("Manual refresh retained unknown usage and isolated synthetic accounts and failure");

  const snapshot = await north.providers.snapshot();
  assert.ok(snapshot.entries.some((entry) => entry.provider === "shared"));
  const models = await north.providers.listModels("pi");
  assert.deepEqual(
    models
      .find(({ label }) => label === "Conformance Reasoner")
      ?.thinkingOptions?.map(({ id }) => id),
    ["off", "low", "high", "max"],
  );
  const modes = await north.providers.listModes("shared");
  assert.ok(modes.some(({ id }) => id === "full-access"));
  const controls = await north.providers.listControls({
    provider: "shared",
    cwd: process.cwd(),
    providerOptions: { plan_mode: true },
  });
  assert.equal(controls.find(({ id }) => id === "plan_mode")?.value, true);
  await assert.rejects(
    north.providers.listControls({
      provider: "shared",
      cwd: process.cwd(),
      providerOptions: { sandbox_mode: "invalid-fixture-option" },
    }),
    { code: "REQUEST_REFUSED" },
  );
  await assert.rejects(
    north.config.renameProvider({ ...rename(northConfig, "invalid"), provider: "codex" }),
    { code: "REQUEST_REFUSED" },
  );
  console.log(
    "Provider catalog, reasoning levels and permitted modes read; invalid draft and edit refused",
  );

  const edited = Promise.withResolvers();
  const reconciled = Promise.withResolvers();
  let events = 0;
  const subscribe = (listener) =>
    north.providers.subscribe(({ entries }) => {
      const shared = entries.find(({ provider }) => provider === "shared");
      if (shared) listener(shared.label);
    });
  const control = subscribe((label) => {
    if (label === "North edited") edited.resolve();
    if (label === "North checked again") reconciled.resolve();
  });
  const unsubscribe = subscribe(() => {
    events++;
  });
  const renamed = await north.config.renameProvider(rename(northConfig, "North edited"));
  assert.equal(sharedLabel(renamed), "North edited");
  console.log("Provider config saved with a new revision");
  await edited.promise;
  unsubscribe();
  const eventsAtRelease = events;
  console.log("Rename emitted the live Provider catalog update");
  await assert.rejects(north.config.renameProvider(rename(northConfig, "stale")), {
    code: "STALE_CONFIG",
  });
  assert.equal(sharedLabel(await north.config.get()), "North edited");
  const recovered = reconnected(routed);
  const fresh = await north.config.get();
  await assert.rejects(
    routedOrigin.config.renameProvider(rename(fresh, "North after dropped reply")),
    { code: "DELIVERY_UNCONFIRMED" },
  );
  await recovered;
  assert.equal(sharedLabel(await north.config.get()), "North after dropped reply");
  assert.equal(sharedLabel(await routed.config.get()), "sdk-south");
  assert.equal(sharedLabel(await south.config.get()), "sdk-south");
  await north.config.renameProvider(rename(await north.config.get(), "North checked again"));
  await reconciled.promise;
  assert.equal(events, eventsAtRelease);
  control();
  console.log(
    "Stale write refused, lost acknowledgement surfaced, route recovered, released listeners quiet",
  );
} finally {
  await Promise.all([north.close(), south.close(), routed.close(), routedOrigin.close()]);
}
