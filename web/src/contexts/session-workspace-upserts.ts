import type { WorkspaceDescriptor } from "@/stores/session-store";
import { normalizeWorkspaceOpaqueId } from "@/utils/workspace-identity";

interface WorkspaceTarget {
  serverId: string;
  workspaceId?: string | null;
}

/** Identity, rather than kind alone, keeps late responses from settling a newer operation. */
export interface WorkspaceArchiveIntent {
  readonly kind: "archive" | "undo";
  readonly serverId: string;
  readonly workspaceId: string;
  readonly agentIds?: ReadonlySet<string>;
}

const intents = new Map<string, WorkspaceArchiveIntent>();

function key(input: WorkspaceTarget): string {
  return JSON.stringify([input.serverId.trim(), normalizeWorkspaceOpaqueId(input.workspaceId)]);
}

function mark(
  input: WorkspaceTarget,
  kind: WorkspaceArchiveIntent["kind"],
): WorkspaceArchiveIntent {
  const intent = { serverId: input.serverId, workspaceId: input.workspaceId ?? "", kind };
  intents.set(key(input), intent);
  return intent;
}

export function isWorkspaceArchiveIntentCurrent(intent: WorkspaceArchiveIntent): boolean {
  return intents.get(key(intent)) === intent;
}

export function settleWorkspaceArchiveIntent(intent: WorkspaceArchiveIntent): void {
  if (isWorkspaceArchiveIntentCurrent(intent)) intents.delete(key(intent));
}

export function markWorkspaceArchivePending(input: WorkspaceTarget): WorkspaceArchiveIntent {
  return mark(input, "archive");
}

export function markWorkspaceArchiveUndoPending(
  input: WorkspaceTarget & { agentIds?: ReadonlySet<string> },
): WorkspaceArchiveIntent {
  const intent = { ...mark(input, "undo"), agentIds: input.agentIds };
  intents.set(key(input), intent);
  return intent;
}

export function isWorkspaceArchiveUndoRestoringAgent(input: {
  serverId: string;
  agentId: string;
}): boolean {
  for (const intent of intents.values()) {
    if (
      intent.serverId === input.serverId &&
      intent.kind === "undo" &&
      intent.agentIds?.has(input.agentId)
    )
      return true;
  }
  return false;
}

export function clearWorkspaceArchivePending(input: WorkspaceTarget): void {
  if (isWorkspaceArchivePending(input)) intents.delete(key(input));
}

export function confirmWorkspaceArchiveUndo(input: WorkspaceTarget): void {
  if (isWorkspaceArchiveUndoPending(input)) intents.delete(key(input));
}

export function isWorkspaceArchivePending(input: WorkspaceTarget): boolean {
  return intents.get(key(input))?.kind === "archive";
}

export function isWorkspaceArchiveUndoPending(input: WorkspaceTarget): boolean {
  return intents.get(key(input))?.kind === "undo";
}

export function shouldSuppressWorkspaceForLocalArchive(input: {
  serverId: string;
  workspace: WorkspaceDescriptor;
}): boolean {
  return isWorkspaceArchivePending({ serverId: input.serverId, workspaceId: input.workspace.id });
}
