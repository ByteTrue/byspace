import { describe, expect, test } from "vitest";
import type { WorkspaceLabelListPayload } from "@/daemon/daemon-connection";
import type { SessionOutboundMessage } from "@/protocol/messages";
import { HostWorkspaceLabelReplica } from "./host-replica";

type LabelUpdate = Extract<SessionOutboundMessage, { type: "workspace.label.update" }>;
type LabelUpdateBody =
  | {
      kind: "upsert";
      label: WorkspaceLabelListPayload["labels"][number];
      previousName?: string;
    }
  | { kind: "remove"; name: string };

function snapshot(
  generation: string,
  headSeq: number,
  labels: WorkspaceLabelListPayload["labels"],
): WorkspaceLabelListPayload {
  return {
    requestId: `list-${headSeq}`,
    labels,
    sync: { mode: "snapshot", generation, headSeq, removals: [] },
  };
}

function update(generation: string, seq: number, body: LabelUpdateBody): LabelUpdate {
  if (body.kind === "remove") {
    return {
      type: "workspace.label.update",
      payload: { kind: "remove", name: body.name, generation, seq },
    };
  }
  return {
    type: "workspace.label.update",
    payload: {
      kind: "upsert",
      label: body.label,
      ...(body.previousName ? { previousName: body.previousName } : {}),
      generation,
      seq,
    },
  };
}

describe("HostWorkspaceLabelReplica", () => {
  test("ignores stale list responses instead of clearing newer labels", () => {
    const replica = new HostWorkspaceLabelReplica();
    expect(replica.applyList(snapshot("gen-1", 1, [{ name: "A", color: "red" }]))).toBe(true);
    expect(
      replica.applyUpdate(
        update("gen-1", 2, { kind: "upsert", label: { name: "B", color: "sky" } }),
      ),
    ).toBe(true);
    expect(
      replica.applyList({
        requestId: "stale",
        labels: [],
        sync: { mode: "snapshot", generation: "gen-1", headSeq: 1, removals: [] },
      }),
    ).toBe(false);
    expect(replica.snapshot()).toEqual({
      labels: [
        { name: "A", color: "red" },
        { name: "B", color: "sky" },
      ],
      cursor: { generation: "gen-1", afterSeq: 2 },
    });

    expect(replica.applyList(snapshot("gen-1", 3, [{ name: "C", color: "sky" }]))).toBe(true);
    expect(replica.snapshot()).toEqual({
      labels: [{ name: "C", color: "sky" }],
      cursor: { generation: "gen-1", afterSeq: 3 },
    });
  });

  test("applies changes removals and accepts a new generation with a lower head", () => {
    const replica = new HostWorkspaceLabelReplica();
    expect(replica.applyList(snapshot("gen-1", 2, [{ name: "A", color: "red" }]))).toBe(true);
    expect(
      replica.applyList({
        requestId: "changes",
        labels: [{ name: "B", color: "sky" }],
        sync: {
          mode: "changes",
          generation: "gen-1",
          headSeq: 3,
          removals: [{ name: "A", seq: 3 }],
        },
      }),
    ).toBe(true);
    expect(replica.snapshot()).toEqual({
      labels: [{ name: "B", color: "sky" }],
      cursor: { generation: "gen-1", afterSeq: 3 },
    });

    expect(replica.applyList(snapshot("gen-2", 0, []))).toBe(true);
    expect(replica.snapshot()).toEqual({
      labels: [],
      cursor: { generation: "gen-2", afterSeq: 0 },
    });
  });
});
