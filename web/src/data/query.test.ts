import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { replicaQueryOptions } from "./query";

describe("replica queries", () => {
  it("keeps a fresh cached value on mount without fetching", () => {
    const queryClient = new QueryClient();
    const queryKey = ["replica", "fresh"];
    queryClient.setQueryData(queryKey, "cached");
    let fetches = 0;
    const observer = new QueryObserver(
      queryClient,
      replicaQueryOptions({
        queryKey,
        pushEvent: "test_replica_update",
        queryFn: async () => {
          fetches += 1;
          return "fetched";
        },
      }),
    );
    const unsubscribe = observer.subscribe(() => undefined);
    try {
      expect(fetches).toBe(0);
      expect(observer.getCurrentResult().data).toBe("cached");
    } finally {
      unsubscribe();
      queryClient.clear();
    }
  });

  it("refetches an explicitly invalidated replica when it mounts again", async () => {
    const queryClient = new QueryClient();
    const queryKey = ["replica", "invalidated"];
    queryClient.setQueryData(queryKey, "stale");
    await queryClient.invalidateQueries({ queryKey, refetchType: "none" });
    let fetches = 0;
    const observer = new QueryObserver(
      queryClient,
      replicaQueryOptions({
        queryKey,
        pushEvent: "test_replica_update",
        queryFn: async () => {
          fetches += 1;
          return "fresh";
        },
      }),
    );
    const unsubscribe = observer.subscribe(() => undefined);
    try {
      await expect.poll(() => observer.getCurrentResult().data).toBe("fresh");
      expect(fetches).toBe(1);
    } finally {
      unsubscribe();
      queryClient.clear();
    }
  });

  it("recovers a replica invalidated while its last observer canceled an in-flight fetch", async () => {
    const queryClient = new QueryClient();
    const queryKey = ["replica", "handoff"];
    queryClient.setQueryData(queryKey, "stale");
    let fetches = 0;
    let started = () => {};
    const fetchStarted = new Promise<void>((resolve) => {
      started = resolve;
    });
    let finishOld = () => {};
    const oldFetch = new Promise<string>((resolve) => {
      finishOld = () => resolve("old");
    });
    const options = replicaQueryOptions({
      queryKey,
      pushEvent: "test_replica_update",
      queryFn: async ({ signal }) => {
        fetches += 1;
        // Consume the abort signal like fetchProvidersSnapshot does.
        expect(signal.aborted).toBe(false);
        if (fetches === 1) {
          started();
          return await oldFetch;
        }
        return "fresh";
      },
    });
    const first = new QueryObserver(queryClient, options);
    const unsubscribeFirst = first.subscribe(() => undefined);
    try {
      const invalidating = queryClient.invalidateQueries({ queryKey });
      await fetchStarted;
      expect(fetches).toBe(1);
      unsubscribeFirst();
      await invalidating;
      expect(queryClient.getQueryState(queryKey)).toMatchObject({
        data: "stale",
        fetchStatus: "idle",
        isInvalidated: true,
      });

      const second = new QueryObserver(queryClient, options);
      const unsubscribeSecond = second.subscribe(() => undefined);
      try {
        await expect.poll(() => second.getCurrentResult().data).toBe("fresh");
        expect(fetches).toBe(2);
      } finally {
        unsubscribeSecond();
      }
    } finally {
      finishOld();
      queryClient.clear();
    }
  });
});
