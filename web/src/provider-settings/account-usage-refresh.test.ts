import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { refreshAccountUsage, type UsageConnection } from "./account-usage-refresh";
import type { ProviderUsageListPayload } from "@/daemon/daemon-connection";

function usage(sourceId: string, accountId: string): ProviderUsageListPayload {
  return {
    requestId: "usage-test",
    fetchedAt: "2030-01-01T00:00:00Z",
    providers: [
      {
        id: `${sourceId}:${accountId}`,
        sourceId,
        hostId: "host-a",
        accountId,
        providerId: sourceId,
        displayName: sourceId,
        refresh: "manual",
        status: "available",
        planLabel: null,
        windows: [],
      },
    ],
  };
}

function pendingConnection() {
  let resolve!: (value: ProviderUsageListPayload) => void;
  const promise = new Promise<ProviderUsageListPayload>((done) => {
    resolve = done;
  });
  let started!: () => void;
  const dispatched = new Promise<void>((done) => {
    started = done;
  });
  const connection: UsageConnection = {
    listProviderAccountUsage: () => {
      started();
      return promise;
    },
  };
  return { connection, resolve, dispatched };
}

const key = ["host", "host-a", "provider-account-usage", "all"];

describe("explicit account usage refresh", () => {
  it("ignores an older response after a newer refresh and preserves other sources", async () => {
    const client = new QueryClient();
    client.setQueryData(key, [
      ...usage("omp", "cached").providers,
      ...usage("muse", "muse").providers,
    ]);
    const older = pendingConnection();
    const newer = pendingConnection();
    const first = refreshAccountUsage({
      queryClient: client,
      connection: older.connection,
      serverId: "host-a",
      sourceId: "omp",
    });
    await older.dispatched;
    const second = refreshAccountUsage({
      queryClient: client,
      connection: newer.connection,
      serverId: "host-a",
      sourceId: "omp",
    });
    await newer.dispatched;
    newer.resolve(usage("omp", "new"));
    await second;
    older.resolve(usage("omp", "old"));
    await first;
    expect(client.getQueryData(key)).toEqual([
      ...usage("muse", "muse").providers,
      ...usage("omp", "new").providers,
    ]);
  });

  it("keeps the last reports and exposes an actionable permission failure", async () => {
    const client = new QueryClient();
    const cached = usage("omp", "cached").providers;
    client.setQueryData(key, cached);
    const connection: UsageConnection = {
      listProviderAccountUsage: async () => {
        throw new Error("Permission denied for provider.usage.list.request");
      },
    };
    await expect(
      refreshAccountUsage({ queryClient: client, connection, serverId: "host-a", sourceId: "omp" }),
    ).rejects.toThrow("Permission denied");
    expect(client.getQueryData(key)).toEqual(cached);
  });

  it("merges concurrent sources without changing another host", async () => {
    const client = new QueryClient();
    client.setQueryData(key, [
      ...usage("omp", "cached").providers,
      ...usage("muse", "cached").providers,
    ]);
    const otherKey = ["host", "host-b", "provider-account-usage", "all"];
    const other = usage("omp", "other-host").providers;
    client.setQueryData(otherKey, other);
    const omp = pendingConnection();
    const muse = pendingConnection();
    const first = refreshAccountUsage({
      queryClient: client,
      connection: omp.connection,
      serverId: "host-a",
      sourceId: "omp",
    });
    const second = refreshAccountUsage({
      queryClient: client,
      connection: muse.connection,
      serverId: "host-a",
      sourceId: "muse",
    });
    await Promise.all([omp.dispatched, muse.dispatched]);
    muse.resolve(usage("muse", "new-muse"));
    await second;
    omp.resolve(usage("omp", "new-omp"));
    await first;
    expect(client.getQueryData(key)).toEqual([
      ...usage("muse", "new-muse").providers,
      ...usage("omp", "new-omp").providers,
    ]);
    expect(client.getQueryData(otherKey)).toEqual(other);
  });

  it.each(["invalidate", "remove"])("does not repopulate a host after %s", async (action) => {
    const client = new QueryClient();
    const cached = usage("omp", "cached").providers;
    client.setQueryData(key, cached);
    const pending = pendingConnection();
    const refresh = refreshAccountUsage({
      queryClient: client,
      connection: pending.connection,
      serverId: "host-a",
      sourceId: "omp",
    });
    await pending.dispatched;
    if (action === "invalidate") await client.invalidateQueries({ queryKey: ["host", "host-a"] });
    else client.removeQueries({ queryKey: ["host", "host-a"] });
    pending.resolve(usage("omp", "late"));
    await refresh;
    expect(client.getQueryData(key)).toEqual(action === "invalidate" ? cached : undefined);
  });
});

it("rejects a report from another host even when the request source matches", async () => {
  const queryClient = new QueryClient();
  const cached = usage("omp", "cached").providers;
  queryClient.setQueryData(key, cached);
  const response = usage("omp", "foreign");
  response.providers[0].hostId = "host-b";
  await expect(
    refreshAccountUsage({
      queryClient,
      serverId: "host-a",
      sourceId: "omp",
      connection: { listProviderAccountUsage: async () => response },
    }),
  ).rejects.toThrow("scope");
  expect(queryClient.getQueryData(key)).toEqual(cached);
});

it("does not restore a revoked account in a replacement connection", async () => {
  const queryClient = new QueryClient();
  const oldKey = ["host", "host-a", "provider-account-usage", 1, null];
  const currentKey = ["host", "host-a", "provider-account-usage", 2, null];
  queryClient.setQueryData(oldKey, usage("omp", "old").providers);
  const pending = pendingConnection();
  const refresh = refreshAccountUsage({
    queryClient,
    serverId: "host-a",
    epoch: 1,
    sourceId: "omp",
    connection: pending.connection,
  });
  await pending.dispatched;
  const current = usage("omp", "replacement").providers;
  queryClient.setQueryData(currentKey, current);
  pending.resolve(usage("omp", "late"));
  await refresh;
  expect(queryClient.getQueryData(currentKey)).toEqual(current);
  await refreshAccountUsage({
    queryClient,
    serverId: "host-a",
    epoch: 2,
    sourceId: "omp",
    connection: {
      listProviderAccountUsage: async () => ({ ...usage("omp", "ignored"), providers: [] }),
    },
  });
  expect(queryClient.getQueryData(currentKey)).toEqual([]);
});
