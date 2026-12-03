import type { ModelBrowserView } from "@/provider-selection/model-browser-view";
import type { ProviderSelectorProvider } from "@/provider-selection/provider-selection";

export type AgentSheetPage =
  | { kind: "home" }
  | { kind: "model" }
  | { kind: "select"; controlId: string };

export const AGENT_SHEET_HOME: AgentSheetPage = { kind: "home" };

export type AgentSheetEscapeOutcome = "clearQuery" | "home" | "close";

export function resolveAgentSheetEscape({
  page,
  query,
}: {
  page: AgentSheetPage;
  query: string;
}): AgentSheetEscapeOutcome {
  if (page.kind === "model" && query.trim().length > 0) return "clearQuery";
  return page.kind === "home" ? "close" : "home";
}

export function resolveModelSheetOpening({
  canSwitchProvider,
  providers,
  selectedProvider,
}: {
  canSwitchProvider: boolean;
  providers: ProviderSelectorProvider[];
  selectedProvider: string;
}): ModelBrowserView {
  if (canSwitchProvider) return { kind: "all" };

  const provider = providers.find((entry) => entry.id === selectedProvider) ?? providers[0] ?? null;
  return provider
    ? { kind: "provider", providerId: provider.id, providerLabel: provider.label }
    : { kind: "all" };
}
