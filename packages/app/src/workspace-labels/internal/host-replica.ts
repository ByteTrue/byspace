import type { WorkspaceLabelDefinition } from "@getpaseo/protocol/workspace-labels";
import { workspaceLabelKey } from "@getpaseo/protocol/workspace-labels";
import type { WorkspaceLabelListPayload } from "@byspace/client/internal/daemon-client";
import type { SessionOutboundMessage } from "@getpaseo/protocol/messages";

type WorkspaceLabelUpdate = Extract<SessionOutboundMessage, { type: "workspace.label.update" }>;

export class HostWorkspaceLabelReplica {
  private readonly labels = new Map<string, WorkspaceLabelDefinition>();
  private publishedLabels: readonly WorkspaceLabelDefinition[] | undefined;
  private cursor: { generation: string; afterSeq: number } | undefined;

  // Keep legacy snapshot spellings for passive chips only. Management and picker
  // consumers continue to receive the original one-definition-per-key catalog.
  private readonly extraSpellings = new Map<string, WorkspaceLabelDefinition[]>();
  private publishedDisplay?: readonly WorkspaceLabelDefinition[];

  get displayLabels(): readonly WorkspaceLabelDefinition[] | undefined {
    if (!this.extraSpellings.size) return undefined;
    return (this.publishedDisplay ??= [
      ...this.readLabels(),
      ...Array.from(this.extraSpellings.values()).flat(),
    ]);
  }

  readLabels(): readonly WorkspaceLabelDefinition[] {
    return (this.publishedLabels ??= [...this.labels.values()]);
  }

  readCursor() {
    return this.cursor;
  }

  private removeDefinition(name: string): void {
    const key = workspaceLabelKey(name);
    this.labels.delete(key);
    this.extraSpellings.delete(key);
  }

  applyList(payload: WorkspaceLabelListPayload): void {
    const snapshot = payload.sync.mode === "snapshot";
    if (snapshot) {
      this.labels.clear();
      this.extraSpellings.clear();
    }
    for (const removal of payload.sync.removals) this.removeDefinition(removal.name);
    for (const label of payload.labels) {
      const key = workspaceLabelKey(label.name);
      const prior = this.labels.get(key);
      if (!snapshot) {
        this.extraSpellings.delete(key);
      } else if (prior && prior.name !== label.name) {
        const extras = this.extraSpellings.get(key) ?? [];
        extras.push(prior);
        this.extraSpellings.set(key, extras);
      }
      this.labels.set(key, label);
    }
    if (snapshot || payload.labels.length || payload.sync.removals.length) {
      this.publishedDisplay = undefined;
      this.publishedLabels = undefined;
    }
    this.cursor = { generation: payload.sync.generation, afterSeq: payload.sync.headSeq };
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
      this.removeDefinition(update.name);
    } else {
      if (update.previousName) this.removeDefinition(update.previousName);
      const key = workspaceLabelKey(update.label.name);
      this.extraSpellings.delete(key);
      this.labels.set(key, update.label);
    }
    this.publishedDisplay = undefined;
    this.publishedLabels = undefined;
    this.cursor = { generation: update.generation, afterSeq: update.seq };
    return true;
  }
}
