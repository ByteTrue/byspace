import type { WorkspaceLabelDefinition } from "@/protocol/workspace-labels";
import { workspaceLabelKey } from "@/protocol/workspace-labels";
import type { WorkspaceLabelListPayload } from "@/daemon/daemon-connection";
import type { SessionOutboundMessage } from "@/protocol/messages";

type WorkspaceLabelUpdate = Extract<SessionOutboundMessage, { type: "workspace.label.update" }>;

export class HostWorkspaceLabelReplica {
  private labels = new Map<string, WorkspaceLabelDefinition>();
  private cursor: { generation: string; afterSeq: number } | undefined;

  snapshot(): {
    labels: WorkspaceLabelDefinition[];
    cursor?: { generation: string; afterSeq: number };
  } {
    return {
      labels: [...this.labels.values()],
      ...(this.cursor ? { cursor: this.cursor } : {}),
    };
  }

  applyList(payload: WorkspaceLabelListPayload): boolean {
    if (
      this.cursor &&
      payload.sync.generation === this.cursor.generation &&
      payload.sync.headSeq < this.cursor.afterSeq
    ) {
      return false;
    }
    if (payload.sync.mode === "snapshot") this.labels.clear();
    for (const removal of payload.sync.removals)
      this.labels.delete(workspaceLabelKey(removal.name));
    for (const label of payload.labels) this.labels.set(workspaceLabelKey(label.name), label);
    this.cursor = { generation: payload.sync.generation, afterSeq: payload.sync.headSeq };
    return true;
  }

  applyUpdate(message: WorkspaceLabelUpdate): boolean {
    const update = message.payload;
    if (
      !this.cursor ||
      update.generation !== this.cursor.generation ||
      update.seq !== this.cursor.afterSeq + 1
    ) {
      return false;
    }
    if (update.kind === "remove") {
      this.labels.delete(workspaceLabelKey(update.name));
    } else {
      if (update.previousName) this.labels.delete(workspaceLabelKey(update.previousName));
      this.labels.set(workspaceLabelKey(update.label.name), update.label);
    }
    this.cursor = { generation: update.generation, afterSeq: update.seq };
    return true;
  }
}
