import { expect, it } from "vitest";
import { createToastHostStore } from "./toast-host-store";

it("keeps keyed updates on their original token, duration, ID and dismissal callback", () => {
  const store = createToastHostStore();
  const reasons: string[] = [];
  const updateKey = {};
  store.show("Original", {
    id: "original",
    updateKey,
    durationMs: 6000,
    onDismiss: (reason) => reasons.push(reason),
  });
  const token = store.getSnapshot()!.token;
  store.show("Updated", { id: "ignored", updateKey, durationMs: 100000 });
  expect(store.getSnapshot()).toMatchObject({
    content: "Updated",
    id: "original",
    token,
    durationMs: 6000,
  });
  store.dismissId("ignored");
  expect(reasons).toEqual([]);
  store.dismissId("original");
  store.dismiss(token);
  expect(reasons).toEqual(["dismissed"]);
});

it("restarts status IDs and rejects stale dismissal tokens", () => {
  const store = createToastHostStore();
  const reasons: string[] = [];
  store.show("Working", {
    id: "status",
    durationMs: null,
    onDismiss: (reason) => reasons.push(reason),
  });
  const old = store.getSnapshot()!.token;
  store.show("Done", { id: "status" });
  store.dismiss(old);
  expect(store.getSnapshot()).toMatchObject({ content: "Done", durationMs: 2200 });
  expect(reasons).toEqual(["replaced"]);
});

it("pauses the host FIFO when a dismissal callback or queued action displays a toast", () => {
  const store = createToastHostStore();
  const events: string[] = [];
  store.show("First", { id: "first", onDismiss: () => store.show("Callback", { id: "callback" }) });
  store.whenIdle({
    callback: () => {
      events.push("queued");
      store.show("Queued", { id: "queued" });
    },
  });
  store.whenIdle({ callback: () => events.push("idle") });
  store.dismissId("first");
  expect(events).toEqual([]);
  store.dismissId("callback");
  expect(events).toEqual(["queued"]);
  store.dismissId("queued");
  expect(events).toEqual(["queued", "idle"]);
});

it("cancels an obsolete reconnect notice while a retry action owns the host", () => {
  const store = createToastHostStore();
  store.show("Retry", { id: "retry", durationMs: null, variant: "error" });
  const reconnect = new AbortController();
  const shown: string[] = [];
  store.whenIdle({ callback: () => shown.push("stale"), signal: reconnect.signal });
  store.whenIdle({ callback: () => shown.push("next") });
  reconnect.abort();
  store.whenIdle({ callback: () => shown.push("already canceled"), signal: reconnect.signal });
  expect(store.getSnapshot()?.content).toBe("Retry");
  store.dismissId("retry");
  expect(shown).toEqual(["next"]);
});

it("shows a still-current status after the user dismisses an action", () => {
  const store = createToastHostStore();
  const reconnect = new AbortController();
  store.show("Retry", { id: "retry", durationMs: null });
  store.whenIdle({ callback: () => store.show("Reconnecting"), signal: reconnect.signal });
  expect(store.getSnapshot()?.content).toBe("Retry");
  store.dismissId("retry");
  expect(store.getSnapshot()?.content).toBe("Reconnecting");
});

it("drops stale actions and notices on unmount without affecting another host", () => {
  const store = createToastHostStore();
  const other = createToastHostStore();
  const events: string[] = [];
  store.show("Stale", { onDismiss: () => events.push("dismissed") });
  store.whenIdle({ callback: () => events.push("stale") });
  other.show("Other");
  store.unmount();
  store.show("After unmount");
  store.whenIdle({ callback: () => events.push("after unmount") });
  expect(store.getSnapshot()).toBeNull();
  store.mount();
  store.whenIdle({ callback: () => events.push("fresh") });
  expect(events).toEqual(["fresh"]);
  expect(other.getSnapshot()?.content).toBe("Other");
});
