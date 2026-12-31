import type { AgentTimelineItem, AgentProvider, AgentMetric } from "@getpaseo/protocol/agent-types";

export interface AgentTimelineRow {
  seq: number;
  timestamp: string;
  item: AgentTimelineItem;
  /** The provider that wrote the row; an agent's history can span providers. */
  readonly provider?: AgentProvider;
  readonly turnId?: string;
  readonly providerMessageId?: string;
  /**
   * Daemon-internal provider-facing prompt text (e.g. including rendered attachments/handoff).
   * Used for reload reconciliation; never emitted over the wire.
   */
  readonly providerPromptText?: string;
  /** True when a submitted prompt was rejected before the provider accepted any turn; never emitted over the wire. */
  readonly rejected?: boolean;
  /** Metrics of the turn this row carries the footer for. */
  readonly turnMetrics?: AgentMetric[];
}
