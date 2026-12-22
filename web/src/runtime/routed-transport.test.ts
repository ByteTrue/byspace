import { expect, test, vi } from "vitest";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { createRoutedTransportFactory } from "./routed-transport";

function fakeOrigin() {
  const messageListeners = new Map<
    string,
    Set<(message: { type: string; payload: Record<string, unknown> }) => void>
  >();
  const frameListeners = new Set<(frame: { routeId: string; payload: Uint8Array }) => void>();
  const statusListeners = new Set<(status: { status: string }) => void>();
  let resolveOpen: ((id: string) => void) | null = null;
  let rejectOpen: ((error: Error) => void) | null = null;
  const sentFrames: Array<{ routeId: string; data: string | Uint8Array }> = [];
  const closedRoutes: string[] = [];
  const cancelledScopes: string[] = [];
  const openCalls: Array<{ serverId: string; scopeId: string }> = [];
  const origin = {
    isConnected: true,
    on(
      type: string,
      handler: (message: { type: string; payload: Record<string, unknown> }) => void,
    ) {
      const set = messageListeners.get(type) ?? new Set();
      set.add(handler);
      messageListeners.set(type, set);
      return () => set.delete(handler);
    },
    subscribeHostFrames(handler: (frame: { routeId: string; payload: Uint8Array }) => void) {
      frameListeners.add(handler);
      return () => frameListeners.delete(handler);
    },
    subscribeConnectionStatus(handler: (status: { status: string }) => void) {
      statusListeners.add(handler);
      handler({ status: "connected" });
      return () => statusListeners.delete(handler);
    },
    openHostRoute(serverId: string, scopeId: string) {
      openCalls.push({ serverId, scopeId });
      return new Promise<string>((resolve, reject) => {
        resolveOpen = resolve;
        rejectOpen = reject;
      });
    },
    sendHostFrame(routeId: string, data: string | Uint8Array) {
      sentFrames.push({ routeId, data });
      return Promise.resolve();
    },
    closeHostRoute(routeId: string) {
      closedRoutes.push(routeId);
    },
    cancelHostRoute(scopeId: string) {
      cancelledScopes.push(scopeId);
    },
  };
  return {
    origin,
    openCalls,
    sentFrames,
    closedRoutes,
    cancelledScopes,
    resolveRoute: (id: string) => resolveOpen?.(id),
    rejectRoute: (error: Error) => rejectOpen?.(error),
    emitMessage: (type: string, payload: Record<string, unknown>) => {
      for (const handler of messageListeners.get(type) ?? []) handler({ type, payload });
    },
    emitFrame: (frame: { routeId: string; payload: Uint8Array }) => {
      for (const handler of frameListeners) handler(frame);
    },
    emitStatus: (status: string) => {
      for (const handler of statusListeners) handler({ status });
    },
  };
}

test("routed transport opens a host route and forwards text and binary frames", async () => {
  const fake = fakeOrigin();
  const factory = createRoutedTransportFactory(
    () => fake.origin as unknown as DaemonConnection,
    "srv_b",
    "scope_1",
  );
  const transport = factory({ url: "ws://routed-host/ws" });
  const onOpen = vi.fn();
  const onMessage = vi.fn();
  const onClose = vi.fn();
  transport.onOpen(onOpen);
  transport.onMessage(onMessage);
  transport.onClose(onClose);
  expect(fake.openCalls).toEqual([{ serverId: "srv_b", scopeId: "scope_1" }]);

  fake.resolveRoute("route_1");
  await vi.waitFor(() => expect(onOpen).toHaveBeenCalled());

  transport.send("hello");
  transport.send(new Uint8Array([1, 2, 3]));
  expect(fake.sentFrames).toEqual([
    { routeId: "route_1", data: "hello" },
    { routeId: "route_1", data: new Uint8Array([1, 2, 3]) },
  ]);

  fake.emitMessage("hosts.route.frame", {
    subscriptionId: "route_1",
    data: '{"ok":true}',
    binary: false,
  });
  expect(onMessage).toHaveBeenLastCalledWith('{"ok":true}', false);
  fake.emitFrame({ routeId: "route_1", payload: new Uint8Array([9, 8]) });
  expect(onMessage).toHaveBeenLastCalledWith(new Uint8Array([9, 8]), true);

  fake.emitMessage("hosts.route.closed", {
    subscriptionId: "route_1",
    code: "resource_limit",
    message: "Host channel output limit reached",
  });
  expect(onClose).toHaveBeenCalledTimes(1);
  expect(onClose.mock.calls[0]?.[0]).toMatchObject({ code: "resource_limit", serverId: "srv_b" });
});

test("routed transport surfaces route-open errors and origin disconnects", async () => {
  const fake = fakeOrigin();
  const transport = createRoutedTransportFactory(
    () => fake.origin as unknown as DaemonConnection,
    "srv_b",
    "scope_2",
  )({
    url: "ws://routed-host/ws",
  });
  const onError = vi.fn();
  const onClose = vi.fn();
  transport.onError(onError);
  transport.onClose(onClose);
  fake.rejectRoute(Object.assign(new Error("Host is offline"), { code: "host_offline" }));
  await vi.waitFor(() => expect(onClose).toHaveBeenCalled());
  expect(onError).toHaveBeenCalled();

  const fake2 = fakeOrigin();
  const transport2 = createRoutedTransportFactory(
    () => fake2.origin as unknown as DaemonConnection,
    "srv_b",
    "scope_3",
  )({
    url: "ws://routed-host/ws",
  });
  const onClose2 = vi.fn();
  transport2.onClose(onClose2);
  fake2.resolveRoute("route_2");
  await vi.waitFor(() => expect(fake2.sentFrames).toEqual([]));
  fake2.emitStatus("disconnected");
  await vi.waitFor(() => expect(onClose2).toHaveBeenCalled());
});

test("closing a routed transport before or after opening cancels the right route", async () => {
  const fake = fakeOrigin();
  const transport = createRoutedTransportFactory(
    () => fake.origin as unknown as DaemonConnection,
    "srv_b",
    "scope_4",
  )({
    url: "ws://routed-host/ws",
  });
  transport.close();
  expect(fake.cancelledScopes).toEqual(["scope_4"]);

  const fake2 = fakeOrigin();
  const transport2 = createRoutedTransportFactory(
    () => fake2.origin as unknown as DaemonConnection,
    "srv_b",
    "scope_5",
  )({
    url: "ws://routed-host/ws",
  });
  fake2.resolveRoute("route_3");
  await vi.waitFor(() => expect(fake2.openCalls).toHaveLength(1));
  await Promise.resolve();
  transport2.close();
  expect(fake2.closedRoutes).toEqual(["route_3"]);
});
