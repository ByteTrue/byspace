import type { AgentSnapshotPayload } from "@getpaseo/protocol/messages";
import { vi } from "vitest";
import type {
  TestTimelineProjection,
  TimelineProjectionModule,
} from "../../../../test-support/client/test-utils/timeline-projection-contract";
import type { ProjectedTimelineFetchPlan } from "@/timeline/timeline-sync-plan";
import type { TimelineResponsePayload } from "@/timeline/viewed-timeline-sync";

// Shared page fixtures exercise client reducers without a running host.
export const { createTestTimelineProjection } = await vi.importActual<TimelineProjectionModule>(
  "../../../../test-support/client/test-utils/timeline-projection",
);

/** The daemon's answer to a page request, over a history whose last row is at `head`. */
export function answerTimelineRead({
  history,
  head,
  request,
  keepsWholeTurns = true,
  limit,
  epoch,
  agentId,
  agent,
}: {
  history: TestTimelineProjection;
  head: number;
  request: ProjectedTimelineFetchPlan;
  /** Off for a host that cuts a page inside a turn, whatever the app prefers. */
  keepsWholeTurns?: boolean;
  limit: number;
  epoch: string;
  agentId: string;
  agent: AgentSnapshotPayload | null;
}): TimelineResponsePayload {
  const window = { minSeq: Math.min(1, head), maxSeq: head };
  const { startSeq, endSeq, ...page } = history.selectPage({
    ...request,
    wholeTurns: keepsWholeTurns && request.wholeTurns,
    limit,
    cursorSeq: request.direction !== "tail" ? request.cursor.seq : undefined,
    bounds: window,
  });
  return {
    ...page,
    requestId: "read",
    agentId,
    agent,
    direction: request.direction,
    projection: "projected",
    epoch,
    reset: false,
    staleCursor: false,
    gap: false,
    window: { ...window, nextSeq: head + 1 },
    startCursor: startSeq === null ? null : { epoch, seq: startSeq },
    endCursor: endSeq === null ? null : { epoch, seq: endSeq },
    error: null,
  };
}
