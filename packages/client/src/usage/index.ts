import type { UsageReportEntry } from "@getpaseo/protocol/messages";
import {
  assertOneUsageSelector,
  HostFeatureUnsupportedError,
  supportsUsageReports,
  // The core module, not `daemon-client.js`: that one carries the strict codec, which lean entry
  // points must not load.
  type DaemonClientCore,
} from "../daemon-client-core.js";
import { requireHostFeature } from "../host-features/index.js";
import { toRequestOptions, type BySpaceRequestOptions } from "../request-options/index.js";

/** One account's usage, as the host last reported it. */
export type BySpaceUsageReportEntry = UsageReportEntry;

interface BySpaceUsageListBaseOptions extends BySpaceRequestOptions {
  /** Skips the host's cache. A host without usage sources ignores it. */
  forceRefresh?: boolean;
  /** Called with each report as it arrives, before the list resolves. */
  onReport?: (report: BySpaceUsageReportEntry) => void;
}

/** Selects the host's own accounts, one agent's accounts, or reports by ID. */
export type BySpaceUsageListOptions = BySpaceUsageListBaseOptions &
  ({ agentId?: string; reportIds?: never } | { agentId?: never; reportIds?: string[] });

export interface BySpaceUsageActions {
  list(options?: BySpaceUsageListOptions): Promise<{ reports: BySpaceUsageReportEntry[] }>;
}

/** @package */
export function createUsageActions(client: DaemonClientCore): BySpaceUsageActions {
  return {
    list: async (options) => {
      // Checked before the host's features, so every host gives an untyped caller the same error.
      assertOneUsageSelector(options);
      requireUsage(client, options?.agentId);
      const { reports } = await client.listUsageReports(
        {
          ...toRequestOptions(options),
          agentId: options?.agentId,
          reportIds: options?.reportIds,
          forceRefresh: options?.forceRefresh,
        },
        options?.onReport,
      );
      return { reports };
    },
  };
}

function requireUsage(client: DaemonClientCore, agentId: string | undefined): void {
  // An older host has no per-agent reports, and the client would answer with an empty list.
  if (agentId !== undefined) {
    requireHostFeature(client, "usageSources", "Update the host to see an agent's usage.");
    return;
  }
  // COMPAT(providerUsageList): added in v0.1.98, remove after 2027-03-26.
  if (!supportsUsageReports(client.hostFeatures())) {
    throw new HostFeatureUnsupportedError("usageSources", "Update the host to see usage.");
  }
}
