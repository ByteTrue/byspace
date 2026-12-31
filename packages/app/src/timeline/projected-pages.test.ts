import { afterEach, expect, it } from "vitest";
import { answerTimelineRead, createTestTimelineProjection } from "@/test/timeline-page";
import type { AgentTimelineItem } from "@getpaseo/protocol/agent-types";
import { selectAgentTimelineState, useSessionStore } from "@/stores/session-store";
import { createTestTimelineOwner } from "@/test/timeline-owner";
import type { StreamItem } from "@/types/stream";
import {
  planTimelineOlderFetch,
  planTimelineTailFetch,
  type ProjectedTimelineFetchPlan,
} from "./timeline-sync-plan";
import type { TimelineResponseApplyOptions, TimelineResponsePayload } from "./viewed-timeline-sync";

const SERVER_ID = "daemon-pages-host";
const TIMEOUT_MS = 120_000;
const PAGE_ROWS = 200;

const prompt = (text: string): AgentTimelineItem => ({ type: "user_message", text });
const reply = (text: string): AgentTimelineItem => ({
  type: "assistant_message",
  text,
  messageId: "reply",
});
const tool = (callId: string, status: "running" | "completed"): AgentTimelineItem => ({
  type: "tool_call",
  callId,
  name: "Read",
  status,
  error: null,
  detail: { type: "read", filePath: "/tmp/file.ts" },
});
const notice = (message: string): AgentTimelineItem => ({
  type: "notification",
  level: "info",
  message,
});
const finishedTools = (name: string, count: number) =>
  Array.from({ length: count }, (_, index) => tool(`${name}-${index + 1}`, "completed"));

function describeItem(item: StreamItem): string {
  if (item.kind === "tool_call" && item.payload.source === "agent") {
    return `${item.payload.data.callId} ${item.payload.data.status}`;
  }
  if (item.kind === "user_message" || item.kind === "assistant_message") return item.text;
  if (item.kind === "notification") return item.message;
  throw new Error(`Unexpected ${item.kind} row`);
}

/** One chat on screen, with deterministic in-memory pages and live updates. */
class OpenChat {
  /** Every page the daemon sent, in order. */
  readonly pages: TimelineResponsePayload[] = [];
  private history = createTestTimelineProjection("codex");
  private head = 0;
  private connected = false;
  append(items: AgentTimelineItem[]) {
    for (const item of items) {
      const seq = ++this.head;
      const timestamp = new Date(seq * 1000);
      const turnId = "turn";
      const { seqStart } = this.history.append({
        item,
        seq,
        timestamp: timestamp.toISOString(),
        turnId,
      });
      if (this.connected)
        this.owner.applyStreamEvent(this.agentId, {
          event: { type: "timeline", item, provider: "codex", turnId },
          seq,
          seqStart,
          epoch: "fixture",
          timestamp,
        });
    }
  }
  private readonly owner = createTestTimelineOwner({
    serverId: SERVER_ID,
    storage: { readTimeline: async () => undefined, commitTimeline: () => undefined },
    canCheckFreshness: () => false,
    fetchPage: (_agentId, request, options) => this.read(request, options),
    fetchLatestTail: async () => {
      await this.read(planTimelineTailFetch());
    },
  });

  constructor(readonly agentId: string) {
    useSessionStore.getState().initializeSession(SERVER_ID, null);
    this.owner.replaceVisibleAgentIds("test", [agentId]);
  }

  async connect(): Promise<void> {
    this.connected = true;
    this.owner.setConnected(true);
    await expect.poll(() => this.owner.getAgentTimelineStatus(this.agentId)).toBe("ready");
  }

  async disconnect(): Promise<void> {
    this.owner.setConnected(false);
    this.connected = false;
  }

  async close(): Promise<void> {
    this.owner.dispose();
    this.connected = false;
    useSessionStore.getState().clearSession(SERVER_ID);
  }

  /** Scrolls up past the loaded history. */
  async loadOlder(): Promise<void> {
    const { range } = this;
    if (!range) throw new Error("The chat has no history to scroll up from");
    await this.read(planTimelineOlderFetch({ epoch: range.epoch, seq: range.startSeq }));
  }

  get range() {
    return selectAgentTimelineState(this.session, this.agentId).range;
  }

  shown(): string[] {
    const { session, agentId } = this;
    return [
      ...(session?.agentStreamTail.get(agentId) ?? []),
      ...(session?.agentStreamHead.get(agentId) ?? []),
    ].map(describeItem);
  }

  private get session() {
    return useSessionStore.getState().sessions[SERVER_ID];
  }

  private async read(request: ProjectedTimelineFetchPlan, options?: TimelineResponseApplyOptions) {
    const page = answerTimelineRead({
      history: this.history,
      head: this.head,
      request,
      keepsWholeTurns: false,
      limit: PAGE_ROWS,
      epoch: "fixture",
      agentId: this.agentId,
      agent: null,
    });
    this.pages.push(page);
    const outcome = this.owner.applyTimelineResponse(page, options);
    if (outcome === "stale") throw new Error("No test rewinds, so no page can be stale");
    return { hasNewer: page.hasNewer, endCursor: page.endCursor, outcome };
  }
}

let chat: OpenChat | undefined;
afterEach(async () => {
  await chat?.close();
  chat = undefined;
});

async function openChat(...items: AgentTimelineItem[]): Promise<OpenChat> {
  chat = new OpenChat("chat");
  chat.append(items);
  await chat.connect();
  return chat;
}

it(
  "shows a tool that finished while disconnected, although the reconnect page leaves it out",
  async () => {
    const before = finishedTools("before", 20);
    const open = await openChat(prompt("Go"), tool("slow", "running"), ...before);
    expect(open.shown().slice(0, 2)).toEqual(["Go", "slow running"]);
    expect(open.range).toMatchObject({ startSeq: 1, endSeq: 22 });

    await open.disconnect();
    // The slow tool's row stays at 2. Its result is the last thing the daemon stored, at 223.
    const missed = finishedTools("missed", PAGE_ROWS);
    open.append([...missed, tool("slow", "completed")]);
    await open.connect();

    const tail = open.pages.at(-1);
    expect(tail).toMatchObject({
      direction: "tail",
      hasOlder: true,
      startCursor: { seq: 23 },
      endCursor: { seq: 223 },
    });
    // The page starts right after the loaded rows, and still has to replace them.
    const missedRows = missed.map((_, index) => `missed-${index + 1} completed`);
    expect(open.shown()).toEqual(missedRows);

    await open.loadOlder();

    expect(open.pages.at(-1)).toMatchObject({ direction: "before", hasOlder: false });
    const beforeRows = before.map((_, index) => `before-${index + 1} completed`);
    expect(open.shown()).toEqual(["Go", "slow completed", ...beforeRows, ...missedRows]);
    expect(open.range).toMatchObject({ startSeq: 1, endSeq: 223 });
  },
  TIMEOUT_MS,
);

it(
  "puts live updates on the row the daemon names, and adds no row for one that is not loaded",
  async () => {
    const recent = finishedTools("recent", PAGE_ROWS - 2);
    const open = await openChat(
      prompt("Go"),
      tool("slow", "running"),
      ...recent,
      tool("loaded", "running"),
      reply("One "),
    );
    const recentRows = recent.map((_, index) => `recent-${index + 1} completed`);
    expect(open.shown()).toEqual([...recentRows, "loaded running", "One "]);
    expect(open.range).toMatchObject({ startSeq: 3, endSeq: 202 });

    // The slow tool's row was not loaded: the update moves the loaded end and shows nothing.
    open.append([reply("two."), tool("slow", "completed")]);
    await expect.poll(() => open.range).toMatchObject({ startSeq: 3, endSeq: 204 });
    expect(open.shown()).toEqual([...recentRows, "loaded running", "One two."]);

    // The daemon starts a new reply row after a tool, and continues one across a notice.
    open.append([tool("loaded", "completed"), reply("Three "), notice("Notice"), reply("four.")]);
    await expect.poll(() => open.range).toMatchObject({ startSeq: 3, endSeq: 208 });
    const loadedRows = [...recentRows, "loaded completed", "One two.", "Three four.", "Notice"];
    expect(open.shown()).toEqual(loadedRows);

    await open.loadOlder();

    expect(open.shown()).toEqual(["Go", "slow completed", ...loadedRows]);
    // Nothing was read again on the way: one page to open the chat, one to scroll up.
    expect(open.pages.map(({ direction }) => direction)).toEqual(["tail", "before"]);
  },
  TIMEOUT_MS,
);
