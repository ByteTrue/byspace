import { describe, expect, it } from "vitest";
import {
  ACTIVITY_HEARTBEAT_THROTTLE_MS,
  createAppActivityTracker,
  type AppActivityTracker,
  type AppActivityTrackerInput,
  type HeartbeatConnection,
  type HeartbeatPayload,
} from "./app-activity-tracker";

const START_MS = new Date("2026-04-19T10:00:00.000Z").getTime();

function createTestClock(initial = START_MS) {
  let t = initial;
  return {
    now: () => t,
    set(ms: number) {
      t = ms;
    },
    advance(ms: number) {
      t += ms;
    },
  };
}

interface FakeHeartbeatConnection extends HeartbeatConnection {
  isConnected: boolean;
  recordedHeartbeats: HeartbeatPayload[];
  latest(): HeartbeatPayload;
  reset(): void;
}

function createFakeHeartbeatConnection(): FakeHeartbeatConnection {
  const recorded: HeartbeatPayload[] = [];
  return {
    isConnected: true,
    recordedHeartbeats: recorded,
    sendHeartbeat(payload) {
      recorded.push(payload);
    },
    latest() {
      const last = recorded.at(-1);
      if (!last) throw new Error("Expected a heartbeat");
      return last;
    },
    reset() {
      recorded.length = 0;
    },
  };
}

function buildTracker(
  overrides: Partial<AppActivityTrackerInput> & {
    connection?: FakeHeartbeatConnection;
    clock?: ReturnType<typeof createTestClock>;
  } = {},
): {
  tracker: AppActivityTracker;
  connection: FakeHeartbeatConnection;
  clock: ReturnType<typeof createTestClock>;
} {
  const connection = overrides.connection ?? createFakeHeartbeatConnection();
  const clock = overrides.clock ?? createTestClock();
  const tracker = createAppActivityTracker({
    connection,
    initialFocusedAgentId: overrides.initialFocusedAgentId ?? "agent-1",
    initialFocusedTerminalId: overrides.initialFocusedTerminalId ?? null,
    initialAppVisible: overrides.initialAppVisible ?? true,
    now: clock.now,
    onAppResumed: overrides.onAppResumed,
  });
  return { tracker, connection, clock };
}

describe("app activity tracker", () => {
  it("includes the latest user-activity time in the next heartbeat", () => {
    const { tracker, connection, clock } = buildTracker();

    clock.advance(5_250);
    tracker.recordUserActivity();
    tracker.maybeSendImmediateHeartbeat();

    expect(connection.latest()).toMatchObject({
      focusedAgentId: "agent-1",
      appVisible: true,
      lastActivityAt: new Date(START_MS + 5_250).toISOString(),
    });
  });

  it("throttles repeated immediate heartbeats within the throttle window", () => {
    const { tracker, connection, clock } = buildTracker();

    tracker.recordUserActivity();
    tracker.maybeSendImmediateHeartbeat();
    expect(connection.recordedHeartbeats).toHaveLength(1);

    clock.advance(ACTIVITY_HEARTBEAT_THROTTLE_MS - 1);
    tracker.recordUserActivity();
    tracker.maybeSendImmediateHeartbeat();
    expect(connection.recordedHeartbeats).toHaveLength(1);

    clock.advance(1);
    tracker.recordUserActivity();
    tracker.maybeSendImmediateHeartbeat();
    expect(connection.recordedHeartbeats).toHaveLength(2);
  });

  it("sends one immediate heartbeat when the focused agent changes", () => {
    const { tracker, connection, clock } = buildTracker();
    tracker.sendHeartbeat(); // simulate the on-connect heartbeat
    expect(connection.recordedHeartbeats).toHaveLength(1);
    connection.reset();

    clock.advance(5_000);
    tracker.setFocusedAgentId("agent-2");

    expect(connection.recordedHeartbeats).toHaveLength(1);
    expect(connection.latest()).toMatchObject({
      focusedAgentId: "agent-2",
      lastActivityAt: new Date(START_MS + 5_000).toISOString(),
    });
  });

  it("ignores focused-agent updates that do not change the value", () => {
    const { tracker, connection } = buildTracker({ initialFocusedAgentId: "agent-1" });

    tracker.setFocusedAgentId("agent-1");

    expect(connection.recordedHeartbeats).toHaveLength(0);
  });

  it("sends one immediate heartbeat when the focused terminal changes", () => {
    const { tracker, connection, clock } = buildTracker({ initialFocusedTerminalId: null });

    clock.advance(5_000);
    tracker.setFocusedTerminalId("terminal-1");

    expect(connection.recordedHeartbeats).toHaveLength(1);
    expect(connection.latest()).toMatchObject({
      focusedAgentId: "agent-1",
      focusedTerminalId: "terminal-1",
      lastActivityAt: new Date(START_MS + 5_000).toISOString(),
    });
  });

  it("drives lastActivityAt forward from system idle polling", () => {
    const { tracker, connection, clock } = buildTracker();

    clock.advance(5_000);
    tracker.notifySystemIdleMs(0);
    clock.advance(5_000);
    tracker.notifySystemIdleMs(0);
    clock.advance(5_000);
    tracker.notifySystemIdleMs(0);
    tracker.sendHeartbeat();

    expect(connection.latest().lastActivityAt).toBe(new Date(START_MS + 15_000).toISOString());
  });

  it("sets lastActivityAt to now minus the system idle time", () => {
    const { tracker, connection, clock } = buildTracker();

    clock.advance(15_000);
    tracker.notifySystemIdleMs(2_000);
    tracker.sendHeartbeat();

    expect(connection.latest().lastActivityAt).toBe(new Date(START_MS + 13_000).toISOString());
  });

  it("ignores failed system idle polls", () => {
    const { tracker, connection, clock } = buildTracker();
    tracker.sendHeartbeat();
    const before = connection.latest().lastActivityAt;

    clock.advance(15_000);
    tracker.notifySystemIdleMs(null);
    tracker.sendHeartbeat();

    expect(connection.latest().lastActivityAt).toBe(before);
  });

  it("never moves lastActivityAt backward from a system idle poll", () => {
    const { tracker, connection, clock } = buildTracker();

    clock.advance(5_000);
    tracker.recordUserActivity();
    const userActivityAt = new Date(clock.now()).toISOString();

    clock.advance(10_000);
    tracker.notifySystemIdleMs(20_000); // would imply activity 5_000 ms before start
    tracker.sendHeartbeat();

    expect(connection.latest().lastActivityAt).toBe(userActivityAt);
  });

  it("runs onAppResumed when becoming visible after backgrounding", () => {
    let resumed: number | null = null;
    const { tracker, connection, clock } = buildTracker({
      initialAppVisible: true,
      onAppResumed: (awayMs) => {
        resumed = awayMs;
      },
    });

    clock.advance(2_000);
    const hideTransition = tracker.notifyAppVisibility(false);
    expect(hideTransition.changed).toBe(true);

    clock.advance(8_000);
    const showTransition = tracker.notifyAppVisibility(true);
    expect(showTransition.changed).toBe(true);
    expect(resumed).toBe(8_000);

    tracker.sendHeartbeat();
    expect(connection.latest()).toMatchObject({
      appVisible: true,
      lastActivityAt: new Date(START_MS + 10_000).toISOString(),
    });
  });

  it("treats no-op visibility transitions as no change", () => {
    const { tracker } = buildTracker({ initialAppVisible: true });
    const result = tracker.notifyAppVisibility(true);
    expect(result.changed).toBe(false);
  });

  it("does not call onAppResumed when transitioning visible→visible or from initial-visible to hidden", () => {
    let resumed: number | null = null;
    const { tracker } = buildTracker({
      initialAppVisible: true,
      onAppResumed: (awayMs) => {
        resumed = awayMs;
      },
    });

    tracker.notifyAppVisibility(false);
    expect(resumed).toBeNull();
  });

  it("skips heartbeats while the connection is disconnected", () => {
    const connection = createFakeHeartbeatConnection();
    connection.isConnected = false;
    const { tracker, clock } = buildTracker({ connection });

    tracker.sendHeartbeat();
    tracker.recordUserActivity();
    tracker.maybeSendImmediateHeartbeat();
    clock.advance(10_000);
    tracker.setFocusedAgentId("agent-2");

    expect(connection.recordedHeartbeats).toHaveLength(0);
  });
});
