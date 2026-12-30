import type { ToolPolicy } from "../web/src/protocol/generated/domains/agent-messages.gen.js";

export interface AgentSnapshot {
  id: string;
  workspaceId?: string;
  cwd: string;
  provider: string;
  title: string | null;
  status: string;
  currentModeId: string | null;
  availableModes: { id: string; label?: string }[];
  requiresAttention?: boolean;
  attentionReason?: "permission" | "finished" | "error" | null;
  pendingPermissions: {
    id: string;
    kind: string;
    name: string;
    title?: string;
    input?: Record<string, unknown>;
    actions?: { id: string; label: string; behavior: "allow" | "deny" }[];
  }[];
}

export type CreateAgent = {
  provider: string;
  cwd: string;
  workspaceId: string;
  title?: string;
  modeId?: string;
  model?: string;
  initialPrompt?: string;
  optimisticMessageId?: string;
  idempotencyKey?: string;
} & (
  | { toolPolicy: ToolPolicy; outputSchema?: never }
  | { toolPolicy?: never; outputSchema?: Record<string, unknown> }
);

export interface AgentClient {
  follow(
    agentId: string,
    cursor: Cursor,
    listener: (page: TimelinePage) => void,
    onError: (error: unknown) => void,
  ): AgentStream;
  observeChild(
    parentAgentId: string,
    subagentId: string,
    listener: (event: ChildEvent) => void,
  ): AgentStream;
  send(
    agentId: string,
    text: string,
    options: { messageId: string; activeTurnBehavior?: "steer" | "interrupt" },
  ): Promise<void>;
  receipt(
    agentId: string,
    messageId: string,
  ): Promise<{
    agentId: string;
    messageId: string;
    status: "unknown" | "pending" | "accepted";
    seq?: number;
  }>;
  interrupt(agentId: string): Promise<void>;
  timeline(agentId: string, options?: PageOptions): Promise<TimelinePage>;
  children(parentAgentId: string): Promise<AgentChild[]>;
  childTimeline(
    parentAgentId: string,
    subagentId: string,
    options?: PageOptions,
  ): Promise<ChildPage>;
  answer(agentId: string, requestId: string, response: AgentAnswer): Promise<void>;
  clearAttention(agentId: string): Promise<void>;
  setMode(agentId: string, modeId: string, expectedProvider: string): Promise<void>;
  sessions(input: { providers: string[]; cwd: string; limit?: number }): Promise<{
    entries: ProviderSession[];
    providerErrors?: { provider: string; message: string }[];
  }>;
  import(
    input: Pick<ProviderSession, "providerId" | "providerHandleId" | "cwd"> & {
      workspaceId: string;
    },
  ): Promise<AgentSnapshot>;
  wait(agentId: string, options?: { timeout?: number; signal?: AbortSignal }): Promise<AgentResult>;
  create(input: CreateAgent): Promise<AgentSnapshot>;
  get(agentId: string): Promise<AgentSnapshot | null>;
}
export interface AgentResult {
  status: "idle" | "error" | "permission" | "timeout";
  lastMessage: string | null;
  final: AgentSnapshot | null;
  error: string | null;
}
export interface ProviderSession {
  providerId: string;
  providerHandleId: string;
  cwd: string;
  title: string | null;
}
export type AgentAnswer = { selectedActionId?: string; metadata?: Record<string, unknown> } & (
  | { behavior: "allow"; updatedInput?: Record<string, unknown> }
  | { behavior: "deny"; message?: string; interrupt?: boolean }
);
export interface Cursor {
  epoch: string;
  seq: number;
}
export type PageOptions = { limit?: number } & (
  | { direction?: "tail"; cursor?: never }
  | { direction: "before" | "after"; cursor: Cursor }
);
interface Page {
  epoch: string;
  reset: boolean;
  staleCursor: boolean;
  gap: boolean;
  hasOlder: boolean;
  hasNewer: boolean;
  window: { minSeq: number; maxSeq: number; nextSeq: number };
}
export interface TimelineItem {
  type: string;
  text?: string;
}
export interface TimelinePage extends Page {
  agentId: string;
  startCursor: Cursor | null;
  endCursor: Cursor | null;
  entries: { seqStart: number; seqEnd: number; timestamp: string; item: TimelineItem }[];
}
export interface AgentChild {
  id: string;
  parentAgentId: string;
  parentSubagentId?: string | null;
  status: string;
  title: string | null;
}
export interface ChildPage extends Page {
  parentAgentId: string;
  subagentId: string;
  rows: { seq: number; timestamp: string; item: TimelineItem }[];
}
export class UnconfirmedDelivery extends Error {
  readonly code = "DELIVERY_UNCONFIRMED";
  constructor(
    readonly agentId: string,
    readonly messageId: string,
  ) {
    super("Delivery unconfirmed. Check the original receipt before taking any further action.");
    this.name = "UnconfirmedDelivery";
  }
}
export interface AgentStream {
  ready: Promise<void>;
  dispose(): void;
}
export interface ChildEvent {
  kind: "timeline";
  parentAgentId: string;
  subagentId: string;
  epoch: string;
  seq: number;
  item: TimelineItem;
}
