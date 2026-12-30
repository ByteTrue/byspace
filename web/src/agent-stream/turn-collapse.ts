import type { StreamItem } from "@/types/stream";
import type { GroupableItem, ToolCallGroupLookup } from "@/tool-calls/detail-level/grouping";
import {
  summarizeToolCalls,
  type OverviewToolCallGroup,
} from "@/tool-calls/detail-level/overview/model";
import { isTurnBoundary } from "./turn-membership";

function firstReplyBlock(tail: StreamItem[], start: number, end: number) {
  let reply = end - 1;
  while (reply >= start && tail[reply]?.kind !== "assistant_message") reply--;
  const last = tail[reply];
  if (last?.kind !== "assistant_message" || !last.messageId) return reply;
  while (reply > start) {
    const previous = tail[reply - 1];
    if (previous?.kind !== "assistant_message" || previous.messageId !== last.messageId) break;
    reply--;
  }
  return reply;
}

function summaryIdentity(
  tail: StreamItem[],
  start: number,
  end: number,
  last: Extract<StreamItem, { kind: "assistant_message" }>,
) {
  const prompt = tail[start - 1]?.kind === "user_message" ? tail[start - 1] : undefined;
  const anchor = prompt ?? tail[start]!;
  const turnId = last.turnId ?? anchor.turnId;
  const replyId = last.messageId ?? last.id;
  const key = turnId && tail[end]?.turnId !== turnId ? "turn:" + turnId : replyId;
  return { prompt, anchor, turnId, id: "turn-summary:" + key };
}

function marker(item: StreamItem) {
  return (
    item.kind === "compaction" ||
    (item.kind === "custom_message" && item.customType === "byspace-provider-switch")
  );
}

/** Project retained history only. A live group the reader opened must survive completion. */
export function collapseTurns(
  tail: StreamItem[],
  groups: ToolCallGroupLookup<OverviewToolCallGroup>,
  latestOpen: boolean,
  expanded: ReadonlySet<string>,
  hasOlder: boolean,
  previouslyUnfolded: ReadonlySet<string> = new Set(),
) {
  let newlyUnfolded: Set<string> | undefined;
  const rows: StreamItem[] = [];
  const nested = new Set<string>();
  const hosts = new Map<string, string>();
  const replacements = new Map<string, string>();
  let start = 0;
  function flush(end: number) {
    const reply = firstReplyBlock(tail, start, end);
    const last = tail[reply];
    if (
      !last ||
      last.kind !== "assistant_message" ||
      reply <= start ||
      (latestOpen && end === tail.length)
    ) {
      rows.push(...tail.slice(start, end));
      return;
    }
    const folded = tail.slice(start, reply);
    const calls: GroupableItem[] = [];
    const details = folded.flatMap<StreamItem>((item) => {
      if (item.kind !== "tool_call" && item.kind !== "thought") return [item];
      const members = groups.get(item.id)?.run.calls ?? [item];
      calls.push(...members);
      return members;
    });
    const hasWork =
      calls.some((call) => call.kind === "tool_call") ||
      folded.some((row) => row.kind === "assistant_message");
    const held = calls.some((call) => previouslyUnfolded.has(call.id));
    const opened = calls.some((call) => expanded.has(call.id));
    if (opened && !held) {
      newlyUnfolded ??= new Set(previouslyUnfolded);
      for (const call of calls) newlyUnfolded.add(call.id);
    }
    if (!hasWork || held || opened) {
      rows.push(...tail.slice(start, end));
      return;
    }
    const { prompt, anchor, id, turnId } = summaryIdentity(tail, start, end, last);
    const open = expanded.has(id);
    rows.push({
      kind: "turn_summary",
      id,
      turnId,
      timestamp: anchor.timestamp,
      timelineCursor: anchor.timelineCursor,
      expanded: open,
      partial: start === 0 && hasOlder,
      tools: summarizeToolCalls(calls).summary,
    });
    for (const item of details) {
      if (marker(item)) {
        rows.push(item);
        continue;
      }
      hosts.set(item.id, id);
      if (open) {
        nested.add(item.id);
        rows.push(item);
      } else replacements.set(item.id, prompt?.id ?? id);
    }
    rows.push(...tail.slice(reply, end));
  }
  for (const [index, item] of tail.entries()) {
    if (item.kind === "user_message") {
      flush(index);
      rows.push(item);
      start = index + 1;
    } else if (index > start && isTurnBoundary(tail[index - 1]!, item)) {
      flush(index);
      start = index;
    }
  }
  flush(tail.length);
  return {
    tail: hosts.size ? rows : tail,
    nested,
    hosts,
    replacements,
    unfolded: newlyUnfolded ?? previouslyUnfolded,
  };
}
