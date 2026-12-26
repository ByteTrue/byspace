import { z } from "zod";

export const TERMINAL_ACTIVITY_STATES = ["idle", "working", "attention"] as const;
export const TERMINAL_ACTIVITY_ATTENTION_REASONS = ["finished", "needs_input"] as const;

export type TerminalActivityState = (typeof TERMINAL_ACTIVITY_STATES)[number];
export type TerminalActivityAttentionReason = (typeof TERMINAL_ACTIVITY_ATTENTION_REASONS)[number];

// Wire shape: a newer daemon may send a state this client does not know yet, so
// validation keeps the raw value. normalizeTerminalActivity degrades unknown
// states to "idle" after validation instead of rejecting the whole payload.
export const TerminalActivitySchema = z.object({
  state: z.unknown(),
  attentionReason: z.unknown().optional(),
  changedAt: z.number(),
});

export type TerminalActivityWire = z.infer<typeof TerminalActivitySchema>;

export interface TerminalActivity {
  state: TerminalActivityState;
  attentionReason?: TerminalActivityAttentionReason | null;
  changedAt: number;
}

export function normalizeTerminalActivity(raw: TerminalActivityWire): TerminalActivity {
  const state = TERMINAL_ACTIVITY_STATES.includes(raw.state as TerminalActivityState)
    ? (raw.state as TerminalActivityState)
    : "idle";
  if (raw.attentionReason === undefined) {
    return { state, changedAt: raw.changedAt };
  }
  const attentionReason = TERMINAL_ACTIVITY_ATTENTION_REASONS.includes(
    raw.attentionReason as TerminalActivityAttentionReason,
  )
    ? (raw.attentionReason as TerminalActivityAttentionReason)
    : null;
  return { state, attentionReason, changedAt: raw.changedAt };
}

export type TerminalActivityStatusBucket = "running" | "needs_input" | "attention";

export function deriveTerminalActivityStatusBucket(
  activity: TerminalActivity | null | undefined,
): TerminalActivityStatusBucket | null {
  if (!activity) return null;
  if (activity.attentionReason === "needs_input") return "needs_input";
  if (activity.attentionReason === "finished") return "attention";
  if (activity.state === "working") return "running";
  if (activity.state === "attention") return "needs_input";
  return null;
}
