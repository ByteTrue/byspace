import type { ProviderSnapshotStatus } from "@/protocol/agent-types";
import { TERMINAL_AGENT_HOOK_PROVIDERS } from "@/settings/terminal-agent-hooks-config";

export interface ProviderDetailSections {
  /** Show the provider's own models, with search and refresh. */
  discoveredModels: boolean;
  /** Show the custom-models section. */
  customModels: boolean;
  /** Show the Terminal section. */
  terminal: boolean;
}

export interface DetailSections {
  statusCheck: boolean;
  installGuide: boolean;
  models: boolean;
  discoveredModels: boolean;
  diagnostics: boolean;
  remove: boolean;
}

/**
 * Which sections of a provider's detail page appear at all.
 */
export function readProviderDetailSections(input: {
  provider: string;
  enabled: boolean;
  status: ProviderSnapshotStatus;
  /** The installation check says the binary is not on the host, even before the snapshot catches up. */
  notInstalled: boolean;
}): ProviderDetailSections {
  const installed = input.status !== "unavailable" && !input.notInstalled;
  return {
    discoveredModels: input.enabled && installed,
    customModels: input.enabled && installed,
    terminal:
      installed &&
      TERMINAL_AGENT_HOOK_PROVIDERS.some((candidate) => candidate.id === input.provider),
  };
}

export function readDetailSections(input: {
  status: ProviderSnapshotStatus;
  enabled: boolean;
  hasInstallGuide: boolean;
  hasCustomModels: boolean;
  hasRetainedModels?: boolean;
  canRemove: boolean;
}): DetailSections {
  const ready = input.status === "ready";
  const loading = input.status === "loading";
  const unavailable = input.status === "unavailable";
  return {
    statusCheck: input.enabled && !ready,
    installGuide: input.enabled && unavailable && input.hasInstallGuide,
    models:
      input.enabled &&
      (ready || loading || input.hasCustomModels || input.hasRetainedModels === true),
    discoveredModels: input.enabled && (ready || loading || input.hasRetainedModels === true),
    diagnostics: input.enabled && !unavailable,
    remove: input.canRemove,
  };
}
