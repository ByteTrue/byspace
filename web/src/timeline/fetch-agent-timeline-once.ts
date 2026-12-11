import type { DaemonConnection } from "@/daemon/daemon-connection";

type TimelineConnection = Pick<DaemonConnection, "fetchAgentTimeline">;
type TimelineRequest = Parameters<TimelineConnection["fetchAgentTimeline"]>[1];
type TimelinePage = Awaited<ReturnType<TimelineConnection["fetchAgentTimeline"]>>;

const inFlightByConnection = new WeakMap<object, Map<string, Promise<TimelinePage>>>();

export function fetchAgentTimelineOnce(
  connection: TimelineConnection,
  agentId: string,
  request: TimelineRequest,
): Promise<TimelinePage> {
  let inFlight = inFlightByConnection.get(connection);
  if (!inFlight) {
    inFlight = new Map();
    inFlightByConnection.set(connection, inFlight);
  }

  const key = `${agentId}:${JSON.stringify(request)}`;
  const existing = inFlight.get(key);
  if (existing) return existing;

  const fetch = connection.fetchAgentTimeline(agentId, request);
  inFlight.set(key, fetch);
  const clear = () => {
    if (inFlight.get(key) === fetch) inFlight.delete(key);
  };
  void fetch.then(clear, clear);
  return fetch;
}
