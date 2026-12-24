import type { PanelDescriptor } from "@/panels/panel-registry";
import { deriveSidebarStateBucket } from "@/sidebar/agent-state";
import type { Agent } from "@/stores/session-store";
import { getProviderIcon } from "@/widgets/provider-icons";

export interface AgentPanelDescriptorState {
  provider: string | null;
  title: string | null;
  status: Agent["status"] | null;
  pendingPermissionCount: number;
  requiresAttention: boolean;
  attentionReason: Agent["attentionReason"] | null;
  isTurnActive: boolean;
  closable: boolean;
}

function formatProviderLabel(provider: string | null): string {
  if (!provider) {
    return "Agent";
  }
  return provider
    .split(/[-_\s]+/)
    .filter((part) => part.length > 0)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(" ");
}

function resolveWorkspaceAgentTabLabel(title: string | null | undefined): string | null {
  if (typeof title !== "string") {
    return null;
  }
  const normalized = title.trim();
  if (!normalized) {
    return null;
  }
  if (normalized.toLowerCase() === "new agent") {
    return null;
  }
  return normalized;
}

export function buildAgentPanelDescriptor(
  state: AgentPanelDescriptorState,
  serverId: string,
): PanelDescriptor {
  const provider = state.provider;
  const label = resolveWorkspaceAgentTabLabel(state.title);
  const icon = getProviderIcon(provider ?? "", serverId);
  const subtitle = provider ? `${formatProviderLabel(provider)} agent` : "Agent";

  return {
    label: label ?? "",
    subtitle,
    tooltip: label ?? subtitle,
    titleState: label ? "ready" : "loading",
    icon,
    closable: state.closable,
    statusBucket: state.status
      ? deriveSidebarStateBucket({
          status: state.isTurnActive ? "running" : state.status,
          pendingPermissionCount: state.pendingPermissionCount,
          requiresAttention: state.requiresAttention,
          attentionReason: state.attentionReason,
        })
      : null,
  };
}
