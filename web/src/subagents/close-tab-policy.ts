import { isChiefMainSession } from "@bytetrue/protocol/agent-labels";
import type { Agent } from "@/stores/session-store";

// Tab closability and auto-open ordering span 6 files (see docs/agent-lifecycle.md#tabs-vs-archive):
// close-tab-policy.ts, agent-panel.tsx (useAgentPanelDescriptor), workspace-tab-menu.ts,
// workspace-bulk-close.ts, agent-visibility.ts, and workspace-layout-actions.ts (addMissingEntityTabs).
export type CloseAgentTabPolicy =
  | { kind: "archive-on-close" }
  | { kind: "layout-only" }
  | { kind: "non-closable" };

export function resolveCloseAgentTabPolicy(
  agent: (Pick<Agent, "parentAgentId"> & { labels?: Record<string, string> }) | null | undefined,
): CloseAgentTabPolicy {
  if (isChiefMainSession(agent?.labels)) {
    return { kind: "non-closable" };
  }
  if (agent?.parentAgentId) {
    return { kind: "layout-only" };
  }

  return { kind: "archive-on-close" };
}
